"""What the UI scenarios share: a browser per person, signed in through
Keycloak as they would, the pages of Gitea, Open WebUI and Garrison's app,
and checks reported as the other steps report them (ok / FAIL).

Selectors of Gitea's and Open WebUI's pages live here, one helper each, so
an upgrade of either means changing this file only.
"""

import base64
import json
import os
import re
import ssl
import sys
import time
import traceback
import urllib.error
import urllib.request

from playwright.sync_api import Page, sync_playwright

DOMAIN = os.environ["DOMAIN"]
PASSWORD = os.environ.get("PASSWORD", "12345678")  # the test people's
ADMIN_USER = os.environ["ADMIN_USER"]
ADMIN_PASSWORD = os.environ["ADMIN_PASSWORD"]
OUT = os.environ.get("OUT", "out")
GIT = f"https://git.{DOMAIN}"
CHAT = f"https://chat.{DOMAIN}"
HOME = f"https://{DOMAIN}"  # the setup and links to join; its pages send people to the app
APP = f"https://app.{DOMAIN}"  # the front end
API = f"https://api.{DOMAIN}"  # what the front end calls

os.makedirs(OUT, exist_ok=True)
failed = 0
shot = 0


def url(name: str) -> str:
    """The page of an app, named <name>.<unit>: https://<name>.<unit>.<domain>/."""
    return f"https://{name}.{DOMAIN}/"


# ---------- checks ----------

def check(name: str, fn, *args, **kwargs):
    """Runs fn; ok if it returns something true, FAIL with why otherwise.
    Returns what fn returned, None on failure."""
    global failed
    t0 = time.time()
    try:
        out = fn(*args, **kwargs)
        if out is False or out is None:
            raise AssertionError("not so")
        print(f"ok    {name}", flush=True)
        return out
    except Exception as e:  # noqa: BLE001 - a check reports every failure
        failed += 1
        why = str(e).strip().splitlines()[0][:300] if str(e).strip() else type(e).__name__
        print(f"FAIL  {name}\n      {why}", flush=True)
        traceback.print_exc(limit=2, file=sys.stderr)
        for p in Person.all:
            p.snap("fail")
        return None
    finally:
        took = time.time() - t0
        if took >= 10:
            print(f"slow  {int(took):4d}s  {name}", flush=True)


def channel_id(url: str) -> str:
    """The channel of an Open WebUI page /channels/<id>[?thread=…]."""
    return url.split("/channels/", 1)[1].split("?", 1)[0].split("/", 1)[0]


def until(seconds: float, fn, *args, every: float = 2, **kwargs):
    """Calls fn until it returns something true, for up to seconds."""
    deadline = time.time() + seconds
    last = None
    while True:
        try:
            out = fn(*args, **kwargs)
            if out:
                return out
        except Exception as e:  # noqa: BLE001
            last = e
        if time.time() >= deadline:
            raise AssertionError(f"not within {seconds:.0f}s" + (f": {last}" if last else ""))
        time.sleep(every)


def section(title: str):
    print(f"# {title}", flush=True)


def done():
    print()
    print("all checks passed" if failed == 0 else f"{failed} check(s) failed")
    sys.exit(1 if failed else 0)


# ---------- reading Gitea, to check what the pages did ----------

_ctx = ssl.create_default_context()
_ctx.check_hostname = False
_ctx.verify_mode = ssl.CERT_NONE


def gitea(path: str, method: str = "GET", body=None):
    """Gitea's API as the platform's admin: for checks, never for actions."""
    req = urllib.request.Request(f"{GIT}/api/v1{path}", method=method,
                                 data=json.dumps(body).encode() if body is not None else None)
    req.add_header("Authorization", "Basic " + base64.b64encode(f"{ADMIN_USER}:{ADMIN_PASSWORD}".encode()).decode())
    req.add_header("Content-Type", "application/json")
    try:
        with urllib.request.urlopen(req, context=_ctx, timeout=20) as r:
            data = r.read()
            return json.loads(data) if data[:1] in (b"{", b"[") else data.decode()
    except urllib.error.HTTPError as e:
        if e.code == 404:
            return None
        raise


def typed(text: str) -> str:
    """text as Open WebUI's editor shows it once typed, or as it was: the
    editor turns -- into a dash and ' into a curly quote as one types."""
    for a, b in (("\u2014", "--"), ("\u2013", "--"), ("\u2019", "'"), ("\u2018", "'"), ("\u201c", '"'), ("\u201d", '"')):
        text = text.replace(a, b)
    return text


def raw(org: str, repo: str, path: str, ref: str = "main"):
    return gitea(f"/repos/{org}/{repo}/raw/{path}?ref={ref}")


def pulls(org: str, repo: str, state: str = "open"):
    return gitea(f"/repos/{org}/{repo}/pulls?state={state}&limit=50") or []


def runs_of(org: str, repo: str, workflow: str) -> int:
    """How many runs workflow has had."""
    runs = gitea(f"/repos/{org}/{repo}/actions/runs?limit=50") or {}
    return sum(1 for r in runs.get("workflow_runs") or [] if r["path"].split("@")[0] == workflow)


def pr_files(org: str, repo: str, n: int):
    return [f["filename"] for f in gitea(f"/repos/{org}/{repo}/pulls/{n}/files") or []]


def newest_pr(org: str, repo: str, author: str, base: str = "main", file: str | None = None, after: int = 0):
    """The newest open pull request of org/repo by author into base, changing file."""
    for p in sorted(pulls(org, repo), key=lambda p: -p["number"]):
        if p["number"] <= after or p["user"]["login"] != author or p["base"]["ref"] != base:
            continue
        if file is None or file in pr_files(org, repo, p["number"]):
            return p["number"]
    return None


def approval(org: str, n: int) -> str:
    """The garrison/approval status of a config pull request: success, pending, failure or ""."""
    sha = gitea(f"/repos/{org}/config/pulls/{n}")["head"]["sha"]
    for s in (gitea(f"/repos/{org}/config/commits/{sha}/status") or {}).get("statuses") or []:
        if s["context"] == "garrison/approval":
            return s["status"]
    return ""


# ---------- people ----------

def _steady(goto):
    """_steady(goto): page.goto, tried again when Chromium says the network
    changed: a VM booting beside the test adds a network device to the host,
    and Chromium drops the page it was loading (ERR_NETWORK_CHANGED)."""
    def steady_goto(url, **kw):
        for attempt in range(3):
            try:
                return goto(url, **kw)
            except Exception as e:
                if "ERR_NETWORK_CHANGED" not in str(e) or attempt == 2:
                    raise
                time.sleep(2)
    return steady_goto


class Person:
    """One person's browser, signed in to Keycloak once for every app."""

    all: list["Person"] = []

    def __init__(self, browser, name: str, password: str = PASSWORD):
        self.name, self.password = name, password
        self.ctx = browser.new_context(ignore_https_errors=True, viewport={"width": 1400, "height": 900})
        self.ctx.set_default_timeout(30_000)
        # Open WebUI keeps whether its sidebar is open in localStorage, and
        # has two buttons named "Open Sidebar": one in the narrow rail, which
        # opens it, and one in the open sidebar, which closes it. Each page
        # starts with it open, and nothing clicks either button.
        self.ctx.add_init_script("try { localStorage.setItem('sidebar', 'true') } catch (e) {}")
        self.page: Page = self.ctx.new_page()
        self.page.goto = _steady(self.page.goto)
        # Open WebUI's release notes ("What's New") open once per person,
        # some seconds after a page loads, over whatever was to be clicked:
        # Playwright closes them whenever they are in the way.
        self.page.add_locator_handler(self.page.locator("div[role='dialog'][aria-modal='true']").filter(has_text="Release Notes"),
                                      self._close_release_notes, no_wait_after=True)
        Person.all.append(self)

    def snap(self, what: str):
        """A screenshot of what the person sees now, into out/."""
        global shot
        shot += 1
        # Once the page has loaded: Gitea's pages after a click, Open
        # WebUI's channels and threads after their spinner.
        p = self.page
        try:
            p.wait_for_load_state("networkidle", timeout=5_000)
        except Exception:  # noqa: BLE001 - Open WebUI keeps a socket open
            pass
        if p.url.startswith(f"{CHAT}/channels/"):
            try:
                p.locator("#chat-input").last.wait_for(timeout=15_000)
                p.wait_for_timeout(1_000)
            except Exception:  # noqa: BLE001 - shot as it is
                pass
        try:
            self.page.screenshot(path=f"{OUT}/{shot:03d}-{self.name}-{re.sub(r'[^a-z0-9]+', '-', what.lower())[:50]}.png")
        except Exception:  # noqa: BLE001 - a screenshot is no reason to fail
            pass

    # Keycloak's sign-in form, wherever an app sends the person to it.
    def keycloak(self):
        p = self.page
        p.wait_for_selector("#username")
        p.fill("#username", self.name)
        p.fill("#password", self.password)
        self.snap("keycloak")
        p.click("#kc-login")

    def sign_in_gitea(self):
        p = self.page
        p.goto(f"{GIT}/user/oauth2/keycloak")
        if p.locator("#username").count():
            self.keycloak()
        p.wait_for_url(f"{GIT}/**")
        p.goto(f"{GIT}/")
        return p.locator(f"img.avatar[alt='{self.name}'], .user-menu, [aria-label='Profile and Settings…']").count() > 0 or \
            self.name in p.content()

    def sign_in_chat(self):
        p = self.page
        p.goto(f"{CHAT}/auth")
        p.get_by_text("Continue with Keycloak").click()
        # Keycloak asks for the password unless the person is signed in
        # there already; which one comes takes a moment to tell.
        chat = re.compile(rf"^{re.escape(CHAT)}/(?!auth)")
        for _ in range(120):
            if p.locator("#username").count():
                self.keycloak()
                break
            if chat.match(p.url):
                break
            p.wait_for_timeout(500)
        p.wait_for_url(chat, timeout=60_000)
        self.dismiss()
        self.snap("chat")
        return True

    def sign_in_home(self):
        """Signs in to Garrison: the bare domain sends the person to the
        app at app.<domain>, which names them."""
        p = self.page
        p.goto(f"{HOME}/")
        if p.locator("#username").count():
            self.keycloak()
        p.wait_for_selector("[data-testid=who]", timeout=60_000)
        self.snap("the app")
        return self.name in p.locator("[data-testid=who]").inner_text()

    def app(self, path: str = "/"):
        """Opens the app at path, signing in first if needed."""
        p = self.page
        p.goto(f"{APP}{path}")
        if p.locator("#username").count():
            self.keycloak()
            p.goto(f"{APP}{path}")
        p.wait_for_selector("[data-testid=who]", timeout=60_000)
        return p

    # ---------- the app: who works, the feed, what waits ----------

    def api_json(self, path: str):
        """One of the API's answers (/v1/...), as the app gets it."""
        p = self.page
        if not p.url.startswith(APP + "/"):
            self.app("/")
        return p.evaluate("url => fetch(url, {credentials: 'include'}).then(r => r.json())", f"{API}{path}")

    def working_for_me(self) -> bool:
        """An agent works for this person now."""
        return any(a.get("for") == self.name for a in (self.api_json("/v1/running") or {}).get("agents") or [])

    def feed_says(self, text: str, **query) -> bool:
        """The person's feed has an entry whose title holds text."""
        q = "&".join(f"{k}={v}" for k, v in query.items())
        return any(text in (e.get("title") or "") for e in self.api_json(f"/v1/events?limit=200&{q}") or [])

    def act_in_app(self, title: str, action: str) -> str:
        """In the app's inbox, opens the change whose title holds title and
        clicks its button action (approve, merge or approve_merge); returns
        what the page then says (its notice, or its error)."""
        label = {"approve": "Approve only", "merge": "Merge", "approve_merge": "Approve and merge"}[action]
        p = self.app("/inbox")
        p.locator("[data-change] a.title", has_text=title).first.click()
        p.locator(".actions button").first.wait_for(timeout=30_000)
        self.snap(f"the change {title}")
        p.locator(".actions button", has_text=re.compile(rf"^{re.escape(label)}$")).first.click()
        p.wait_for_selector("[data-testid=notice], [data-testid=error]", timeout=90_000)
        self.snap(f"{action} of {title}")
        return p.locator("[data-testid=notice], [data-testid=error]").first.inner_text()

    # ---------- the app's People page and its links ----------

    def invite(self, unit: str = "", role: str = "member", note: str = "") -> str:
        """Makes a link on the People page; returns it, as shown once."""
        p = self.app("/people")
        form = p.locator("form.form", has_text="Invite someone")
        form.locator("select[name=unit]").select_option(unit)
        if unit:
            form.locator("select[name=role]").select_option(role)
        form.locator("input[name=note]").fill(note)
        form.get_by_role("button", name="Make the link").click()
        p.wait_for_selector("[data-testid=link] code")
        self.snap(f"invite {unit or 'no unit'}")
        return p.locator("[data-testid=link] code").inner_text().strip()

    def password_link(self, username: str) -> str:
        """Makes a link for username to set a new password; returns it."""
        p = self.app("/people")
        p.locator("[data-testid=people] li", has=p.locator(f".pe:text-is('{username}')")).get_by_role("button", name="Password link").click()
        p.wait_for_selector("[data-testid=link] code")
        self.snap(f"password link {username}")
        return p.locator("[data-testid=link] code").inner_text().strip()

    def revoke(self, note: str):
        """Revokes the open link whose note is note."""
        p = self.app("/people")
        p.locator("[data-testid=invites] li", has_text=note).get_by_role("button", name="Revoke").click()
        p.wait_for_selector("[data-testid=notice]")
        self.snap("revoked")
        return "no longer works" in p.locator("[data-testid=notice]").inner_text()

    def join(self, link: str, username: str = "") -> str:
        """Opens a link and fills in its form with the person's password
        (and username, for an invite); returns the page's heading."""
        p = self.page
        p.goto(link)
        self.snap("join")
        if username:
            p.fill("input[name=username]", username)
        p.fill("input[name=password]", self.password)
        p.fill("input[name=again]", self.password)
        p.locator("form button.primary").click()
        p.wait_for_selector("h1")
        self.snap("joined")
        return p.locator("h1").inner_text()

    def link_works(self, link: str) -> bool:
        p = self.page
        p.goto(link)
        return p.locator("form input[name=password]").count() > 0

    def first_visit(self) -> bool:
        """Signs in to Garrison for the first time: the bare domain sends the person
        to Gitea once, which makes their account, and they come back."""
        p = self.page
        p.goto(f"{HOME}/")
        if p.locator("#username").count():
            self.keycloak()
        p.wait_for_selector("#gitea, [data-testid=who]")
        if p.locator("#gitea").count():
            self.snap("first visit")
            p.click("#gitea")
            p.wait_for_url(re.compile(rf"^({re.escape(GIT)}|{re.escape(HOME)}|{re.escape(APP)})/"), timeout=60_000)
            p.goto(f"{HOME}/")
        p.wait_for_selector("[data-testid=who]", timeout=60_000)
        self.snap("the app")
        return self.name in p.locator("[data-testid=who]").inner_text()

    # ---------- Open WebUI ----------

    def _close_release_notes(self, dialog=None):
        """Closes Open WebUI's release notes: its Okay button (whatever its
        apostrophe), else Escape; then waits for the dialog to be gone."""
        p = self.page
        dialog = dialog or p.locator("div[role='dialog'][aria-modal='true']").filter(has_text="Release Notes")
        try:
            ok = dialog.get_by_role("button", name=re.compile(r"^\s*Okay", re.I))
            if ok.count():
                ok.first.click(timeout=5_000, force=True)
            else:
                p.keyboard.press("Escape")
            dialog.first.wait_for(state="hidden", timeout=5_000)
        except Exception:  # noqa: BLE001 - Escape as the last word
            p.keyboard.press("Escape")

    def dismiss(self):
        """Closes Open WebUI's release notes, shown at a first sign-in."""
        p = self.page
        p.wait_for_timeout(1500)
        if p.locator("div[role='dialog'][aria-modal='true']").filter(has_text="Release Notes").count():
            self._close_release_notes()

    def channel(self, name: str):
        """Opens a channel from the sidebar."""
        p = self.page
        p.goto(f"{CHAT}/")
        self.dismiss()
        # By its address: the link's text gains an unread count.
        cid = next(c["id"] for c in self.owui("/api/v1/channels/") if c["name"] == name)
        link = p.locator(f"a[href$='/channels/{cid}']")
        # The sidebar renders after the page, and may not list a channel
        # made since it loaded. Its Channels section may be closed, and opens
        # on a click; a click on an open one closes it, so it is clicked only
        # when no channel at all shows.
        for attempt in range(6):
            try:
                link.first.wait_for(timeout=5_000)
                break
            except Exception:  # noqa: BLE001 - not shown (yet)
                if attempt == 5:
                    raise
            if p.locator("a[href*='/channels/']").count():
                p.reload()  # open, without it
            elif p.get_by_text("Channels", exact=True).first.is_visible():
                p.get_by_text("Channels", exact=True).first.click()  # closed
        link.first.click()
        p.wait_for_url(f"{CHAT}/channels/**")
        p.wait_for_selector("#chat-input")
        return channel_id(p.url)

    def has_channel(self, name: str) -> bool:
        return any(c["name"] == name for c in self.owui("/api/v1/channels/"))

    def owui(self, path: str):
        """Open WebUI's API as the page itself calls it, with the person's
        session, which lives in Open WebUI's pages only."""
        for attempt in range(2):
            if not self.page.url.startswith(CHAT) or "/auth" in self.page.url:
                self.page.goto(f"{CHAT}/")
                try:
                    self.page.wait_for_function("() => !!localStorage.token", timeout=15_000)
                except Exception:  # noqa: BLE001 - no session: the 401 below signs in
                    pass
            status, out = self.page.evaluate(
                "path => fetch(path, {headers: {Authorization: 'Bearer ' + localStorage.token}})"
                ".then(async r => [r.status, await r.json().catch(() => null)])", path)
            if status != 401 or attempt:
                return out
            # Open WebUI ended the session (its Keycloak token was not
            # renewed): visible in the log, then signed in again.
            print(f"info  Open WebUI signed {self.name} out; signing in again", flush=True)
            self.sign_in_chat()

    def owui_list(self, path: str) -> list:
        """A list from Open WebUI's API; empty while it answers with an
        error instead (a {"detail": ...}), so a wait goes on."""
        out = self.owui(path)
        return out if isinstance(out, list) else []

    def mention(self, box, agent: str, retries: int = 3):
        """In the editor box: types @agent and picks it from the list. The
        page knows the agents there were when it loaded; one of a unit
        made since appears after a reload, as for a person."""
        p = self.page
        option = p.locator("button.selected-command-option-button, button[data-selected='true']").filter(has_text=agent)
        for attempt in range(retries):
            box.click()
            p.keyboard.press("Control+A")
            p.keyboard.press("Delete")
            p.keyboard.type("@" + agent)
            try:
                option.first.wait_for(timeout=10_000)
                break
            except Exception:  # noqa: BLE001 - not offered (yet)
                if attempt == retries - 1:
                    raise
                p.reload()
                box.wait_for()
        option.first.click()
        p.wait_for_timeout(500)  # the editor swallows keys while it inserts the mention

    def say(self, agent: str, text: str) -> str:
        """In the open channel: types @agent, picks it from the list, types
        text and sends it. Returns the message's id."""
        p = self.page
        cid = channel_id(p.url)
        before = {m["id"] for m in self.owui_list(f"/api/v1/channels/{cid}/messages?skip=0&limit=50")}
        self.mention(p.locator("#chat-input"), agent)
        p.keyboard.type(" " + text)
        p.keyboard.press("Enter")
        mine = until(30, lambda: [m for m in self.owui_list(f"/api/v1/channels/{cid}/messages?skip=0&limit=50")
                                  if m["id"] not in before and agent in (m.get("content") or "")])
        self.snap(f"asked {agent}")
        return mine[0]["id"]

    def answer(self, message: str, agent: str, seconds: float = 600) -> str:
        """The agent's answer in the thread of message, once finished; opens
        the thread on the page."""
        p = self.page
        cid = channel_id(p.url)

        def finished():
            for m in self.owui_list(f"/api/v1/channels/{cid}/messages/{message}/thread?limit=50"):
                meta = m.get("meta") or {}
                if meta.get("model_id") == agent and meta.get("done"):
                    return m.get("content") or " "
            return None
        text = until(seconds, finished, every=5)
        p.goto(f"{CHAT}/channels/{cid}?thread={message}")
        p.wait_for_timeout(2000)
        self.snap(f"answer of {agent}")
        return text

    def ask(self, channel: str, agent: str, text: str, seconds: float = 600) -> str:
        """Asks agent, as typed after @ (its name in the chat) in channel,
        where it works in that unit. The agents are garrison's: the
        model of @operator is garrison/operator."""
        self.channel(channel)
        return self.answer(self.say(agent, text), "garrison/" + agent, seconds)

    def answers(self, message: str, agent: str) -> list[str]:
        """The finished answers of agent in the thread of message of the open
        channel, oldest first."""
        cid = channel_id(self.page.url)
        done = [m for m in self.owui_list(f"/api/v1/channels/{cid}/messages/{message}/thread?limit=50")
                if (m.get("meta") or {}).get("model_id") == agent and (m.get("meta") or {}).get("done")]
        return [m.get("content") or " " for m in sorted(done, key=lambda m: m.get("created_at") or 0)]

    def answer_ids(self, message: str, agent: str) -> list[str]:
        """The ids of agent's finished answers in the thread of message of
        the open channel, oldest first."""
        cid = channel_id(self.page.url)
        done = [m for m in self.owui_list(f"/api/v1/channels/{cid}/messages/{message}/thread?limit=50")
                if (m.get("meta") or {}).get("model_id") == agent and (m.get("meta") or {}).get("done")]
        return [m["id"] for m in sorted(done, key=lambda m: m.get("created_at") or 0)]

    def next_answer(self, message: str, agent: str, seen: int, seconds: float = 600) -> str:
        """The agent's answer after the first seen ones in the thread of
        message, once finished; shows the thread."""
        cid = channel_id(self.page.url)
        text = until(seconds, lambda: (self.answers(message, agent)[seen:] or [None])[-1], every=5)
        self.page.goto(f"{CHAT}/channels/{cid}?thread={message}")
        self.page.wait_for_timeout(2000)
        self.snap(f"answer {seen + 1} of {agent}")
        return text

    def sidebar_has(self, name: str) -> bool:
        """Whether Open WebUI's sidebar shows the channel name to the person,
        as they see it after loading the page. Every signed-in person has
        garrison's channel: until its link shows, the list is not there yet
        (a page loaded right after Open WebUI started can show none), so
        it loads the page again, signing in again on the second try; a
        sidebar that never shows it is a failure, not an answer."""
        p = self.page
        links = p.locator("a[href*='/channels/']")
        garrison = links.filter(has_text=re.compile(r"^\s*#?\s*garrison\b"))
        for attempt in range(4):
            if attempt == 2:
                self.sign_in_chat()
            p.goto(f"{CHAT}/")
            self.dismiss()
            try:
                garrison.first.wait_for(timeout=15_000)
                break
            except Exception:  # noqa: BLE001 - closed, or not loaded yet
                # The section may be closed: a click opens it.
                if p.get_by_text("Channels", exact=True).first.is_visible():
                    p.get_by_text("Channels", exact=True).first.click()
                    try:
                        garrison.first.wait_for(timeout=5_000)
                        break
                    except Exception:  # noqa: BLE001
                        pass
        else:
            self.snap("sidebar without channels")
            raise AssertionError(f"{self.name}'s sidebar shows no channels, not even garrison's")
        self.snap(f"sidebar, looking for {name}")
        return links.filter(has_text=re.compile(rf"^\s*#?\s*{re.escape(name)}\b")).count() > 0

    def reads(self, cid: str) -> bool:
        """Whether Open WebUI lets the person read the messages of the channel
        cid, asked by its id as a link to it would."""
        out = self.owui(f"/api/v1/channels/{cid}/messages?skip=0&limit=5")
        return isinstance(out, list)

    def reply(self, message: str, text: str, agent: str = ""):
        """Replies in the thread of message of the open channel. With agent,
        the reply mentions it, as a person must for an agent to answer in a
        thread: Open WebUI calls a model only when a message mentions it."""
        p = self.page
        cid = channel_id(p.url)
        # The thread's box, not the channel's: the pane opens after the page,
        # and now and then not at all, so the thread is opened again.
        box = p.locator("#chat-input[aria-label='Reply to thread...']")

        def open_thread():
            for tries in range(3):
                p.goto(f"{CHAT}/channels/{cid}?thread={message}")
                try:
                    box.wait_for(timeout=20_000)
                    return
                except Exception:  # noqa: BLE001
                    if tries == 2:
                        self.snap("no thread pane")
                        raise
        open_thread()
        # The pane redraws as its messages load and takes the focus away
        # mid-typing; type again until the box holds the whole text.
        for attempt in range(5):
            if agent:
                # The redraw can also close the list of agents before one
                # is picked: that is tried again here, reloading the thread.
                try:
                    self.mention(box, agent, retries=1)
                except Exception:  # noqa: BLE001
                    if attempt == 4:
                        raise
                    open_thread()
                    continue
                p.keyboard.type(" " + text)
            else:
                box.click()
                p.keyboard.press("Control+A")
                p.keyboard.press("Delete")
                p.keyboard.type(text)
            p.wait_for_timeout(700)
            held = typed(box.inner_text())
            if held.strip().endswith(typed(text)) and (not agent or agent in held):
                break
        else:
            raise AssertionError(f"the thread's box holds {box.inner_text()!r}")
        # Enter in the thread's box does not send; its button does.
        p.locator("#send-message-button").last.click()
        until(20, lambda: any(typed(text) in typed(m.get("content") or "")
                              for m in self.owui_list(f"/api/v1/channels/{cid}/messages/{message}/thread?limit=50")))
        self.snap("replied")
        return True

    def reply_to(self, message: str, to: str, text: str) -> dict:
        """In the thread of message of the open channel, answers the message
        to with its Reply button, as a person does to go on with the agent
        that wrote it, without mentioning it. Returns the posted message."""
        p = self.page
        cid = channel_id(p.url)
        box = p.locator("#chat-input[aria-label='Reply to thread...']")
        # A message's id is on two nested elements; its tools are on the outer.
        target = p.locator(f"[id='message-{message}-{to}']").first
        for attempt in range(5):
            p.goto(f"{CHAT}/channels/{cid}?thread={message}")
            try:
                box.wait_for(timeout=20_000)
                target.wait_for(timeout=20_000)
                # Its tools show while the pointer is over it.
                target.hover()
                target.locator("button[aria-label='Reply']").first.click(timeout=10_000)
                # The box then says whom it answers.
                p.get_by_text("Replying to", exact=False).first.wait_for(timeout=10_000)
                box.click()
                p.keyboard.type(text)
                p.wait_for_timeout(700)
                if typed(box.inner_text()).strip().endswith(typed(text)):
                    break
            except Exception:  # noqa: BLE001 - the pane redrew under the pointer
                if attempt == 4:
                    self.snap("no Reply")
                    raise
        else:
            raise AssertionError(f"the thread's box holds {box.inner_text()!r}")
        self.snap("replying")
        p.locator("#send-message-button").last.click()
        sent = until(20, lambda: next((m for m in self.owui_list(f"/api/v1/channels/{cid}/messages/{message}/thread?limit=50")
                                       if typed(text) in typed(m.get("content") or "")), None))
        self.snap("replied with Reply")
        return sent

    # ---------- Gitea ----------

    def gitea_form(self, path: str):
        self.page.goto(f"{GIT}{path}", wait_until="domcontentloaded")

    def create_org(self, name: str):
        p = self.page
        p.goto(f"{GIT}/org/create", wait_until="domcontentloaded")
        p.fill("#org_name", name)
        p.locator("input[name='visibility'][value='1']").check(force=True)  # limited: everyone signed in
        self.snap("new organisation")
        p.get_by_role("button", name="Create Organization").click()
        # Gitea goes to the organisation's page or its dashboard.
        p.wait_for_url(re.compile(rf"^{re.escape(GIT)}/(org/)?{re.escape(name)}(/|$)"))
        self.snap(f"created {name}")
        return True

    def create_branch(self, org: str, repo: str, branch: str, base: str = "main"):
        """Gitea's branch list: Create branch, from base."""
        p = self.page
        p.goto(f"{GIT}/{org}/{repo}/branches", wait_until="domcontentloaded")
        # Each branch's row has its "create a branch from here" button.
        row = p.locator("table tr").filter(has_text=re.compile(rf"^\s*{re.escape(base)}\s")).first
        (row.locator(".show-create-branch-modal") if row.count() else p.locator(".show-create-branch-modal")).first.click()
        p.locator("input#new_branch_name:visible").fill(branch)
        p.get_by_role("button", name="Confirm").click()
        until(20, lambda: gitea(f"/repos/{org}/{repo}/branches/{branch}"))
        self.snap(f"branch {branch}")
        return True

    def approve(self, org: str, repo: str, n: int):
        """Reviews a pull request in Gitea: Files changed, Review, Approve."""
        p = self.page
        # The Review button opens its form once the page's script runs; a
        # click before that opens nothing, so it tries again on a fresh page.
        box = p.locator("textarea[name='content']:visible").first
        # Gitea's page itself is slow at times: that is tried again too.
        for _ in range(4):
            try:
                p.goto(f"{GIT}/{org}/{repo}/pulls/{n}/files", wait_until="domcontentloaded")
                p.locator(".js-btn-review").first.click()
                box.wait_for(state="visible", timeout=8000)
                break
            except Exception:  # noqa: BLE001 - tried again on a fresh page
                p.wait_for_timeout(2000)
        box.fill("Looks right.")
        p.locator("button[name='type'][value='approve']:visible").click()
        until(20, lambda: any(r["state"] == "APPROVED" and r["user"]["login"] == self.name
                              for r in gitea(f"/repos/{org}/{repo}/pulls/{n}/reviews") or []))
        self.snap(f"approved {org}/{repo}#{n}")
        return True

    # Gitea's pages wait for the document, not for every image and script
    # of it: one slow avatar once held a page past the timeout.
    def can_merge(self, org: str, repo: str, n: int) -> bool:
        """Whether the pull request's page lets this person merge now. An
        owner is offered to merge "when checks succeed", Gitea's auto-merge:
        that is no merge now."""
        p = self.page
        p.goto(f"{GIT}/{org}/{repo}/pulls/{n}", wait_until="domcontentloaded")
        p.wait_for_timeout(1500)
        b = p.get_by_role("button", name=re.compile(r"^\s*Create merge commit\s*$"))
        return b.count() > 0 and b.first.is_enabled() and "enough required approvals" not in p.content()

    def merge(self, org: str, repo: str, n: int):
        """Merges a pull request with its page's button, and confirms.
        Right after an approval Gitea may still be checking the pull request
        and offer only "merge when all checks succeed"; that schedule waits
        for a check to change, and they all passed already, so it never
        merges. Then it cancels the schedule, as a person would, and merges
        again."""
        p = self.page
        merged = lambda: (gitea(f"/repos/{org}/{repo}/pulls/{n}") or {}).get("merged")
        for attempt in range(3):
            if merged():
                break
            p.goto(f"{GIT}/{org}/{repo}/pulls/{n}", wait_until="domcontentloaded")
            cancel = p.get_by_role("button", name=re.compile("Cancel auto merge", re.I))
            if cancel.count():
                cancel.first.click()
                p.wait_for_load_state("domcontentloaded")
                p.wait_for_timeout(3000)
                continue
            p.get_by_role("button", name="Create merge commit").first.click()
            p.locator("button[name='do'][value='merge']:visible").click()
            try:
                until(20 if attempt < 2 else 60, merged)
                break
            except AssertionError:
                self.snap(f"not merged yet {org}/{repo}#{n}")
                p.wait_for_timeout(5000)
        else:
            until(30, merged)
        self.snap(f"merged {org}/{repo}#{n}")
        return True

    def open_pr(self, org: str, repo: str, head: str, base: str, title: str) -> int:
        """Compares head with base in Gitea and opens the pull request."""
        p = self.page
        def opened():
            return next((x["number"] for x in pulls(org, repo) if x["head"]["ref"] == head and x["base"]["ref"] == base), None)
        for _ in range(2):  # a request the page drops halfway is tried again
            p.goto(f"{GIT}/{org}/{repo}/compare/{base}...{head}", wait_until="domcontentloaded")
            p.get_by_role("button", name="New Pull Request").click()
            p.fill("form#new-issue #issue_title", title)
            p.locator("form#new-issue").get_by_role("button", name="Create Pull Request").click()
            try:
                p.wait_for_url(re.compile(rf"/{org}/{repo}/pulls/\d+"))
                break
            except Exception:  # noqa: BLE001
                if opened():
                    break
        self.snap(f"opened {title}")
        return until(10, opened)

    def edit_file(self, org: str, repo: str, path: str, content: str, branch: str = "main",
                  new_branch: str | None = None, message: str = "Change it", new: bool = False) -> str:
        """Gitea's web editor: replaces the file's content (or, new, writes
        a new file), then commits to branch, or to new_branch and on to the
        new pull request's page. Returns where the page ends up."""
        p = self.page
        if new:
            # Typed as a person does, from the repo's root: the page makes
            # each "/" a folder. Filled before its script has started, the
            # field was reset, and the path became the folder alone.
            p.goto(f"{GIT}/{org}/{repo}/_new/{branch}/", wait_until="load")
            p.locator(".monaco-editor textarea").first.wait_for()
            p.locator("#file-name").click()
            p.keyboard.type(path)
            until(10, lambda: p.locator("input[name='tree_path']").input_value() == path, every=0.3)
        else:
            p.goto(f"{GIT}/{org}/{repo}/_edit/{branch}/{path}", wait_until="domcontentloaded")
        editor = p.locator(".monaco-editor textarea").first
        editor.wait_for()
        editor.focus()
        p.keyboard.press("Control+A")
        p.keyboard.press("Delete")
        # Pasted, as a person would: typed, the editor would indent each
        # new line after the last.
        editor.evaluate("""(t, text) => { const d = new DataTransfer(); d.setData('text/plain', text);
            t.dispatchEvent(new ClipboardEvent('paste', {clipboardData: d, bubbles: true, cancelable: true})); }""", content)
        p.wait_for_timeout(500)
        p.fill("input[name='commit_summary']", message)
        if new_branch:
            p.locator("input[name='commit_choice'][value='commit-to-new-branch']").check(force=True)
            p.fill("input[name='new_branch_name']", new_branch)
        else:
            p.locator("input[name='commit_choice'][value='direct']").check(force=True)
        p.locator("#commit-button").click()
        p.wait_for_timeout(3000)
        self.snap(f"edited {path}")
        return p.url

    def scheduled_run(self, org: str, repo: str, workflow: str):
        """The newest run of workflow that its schedule started, from the
        repo's Actions tab: opens it and returns its page's text once it
        has finished, None while there is none."""
        p = self.page
        p.goto(f"{GIT}/{org}/{repo}/actions?workflow={workflow}", wait_until="domcontentloaded")
        runs = p.locator(".flex-item").filter(has_text="Scheduled")
        if not runs.count():
            return None
        runs.first.locator("a[href*='/actions/runs/']").first.click()
        p.wait_for_url(re.compile(r"/actions/runs/\d+"))
        # Found as soon as it starts: its page shows how it ended once it has.
        def finished():
            text = p.locator("body").inner_text()
            return text if re.search(r"\b(Success|Failure|Cancelled)\b", text) else None
        return until(120, finished, every=3)

    def run_log(self, step: str) -> str:
        """Opens a step of the open run and returns its log."""
        p = self.page
        p.get_by_text(step).first.click()
        p.wait_for_timeout(2000)
        return "\n".join(p.locator(".job-step-logs, .job-log-line").all_inner_texts())

    def disable_workflow(self, org: str, repo: str, workflow: str) -> bool:
        """The Actions tab's menu of a workflow: Disable Workflow."""
        p = self.page
        p.goto(f"{GIT}/{org}/{repo}/actions?workflow={workflow}", wait_until="domcontentloaded")
        # The tab offers the menu for a workflow it does not have, too.
        if not p.locator(f"a.item[href^='?workflow={workflow}']").count():
            raise AssertionError(f"the Actions tab lists no {workflow}")
        p.locator("button.dropdown:has(.octicon-kebab-horizontal)").click()
        p.locator("a.item", has_text="Disable Workflow").click()
        p.wait_for_timeout(2000)
        p.goto(f"{GIT}/{org}/{repo}/actions?workflow={workflow}", wait_until="domcontentloaded")
        self.snap(f"disabled {workflow}")
        return p.locator("a.item", has_text="Enable Workflow").count() > 0

    def page_shows(self, name: str, *texts: str) -> bool:
        p = self.page
        p.goto(url(name))
        html = p.content()
        return all(t in html for t in texts)

    def background(self, name: str) -> str:
        """The computed background colour of an app's page, e.g. rgb(46, 125, 50)."""
        p = self.page
        p.goto(url(name))
        return p.evaluate("() => getComputedStyle(document.body).backgroundColor")


def browser():
    """Chromium, with every name of the installation on this machine."""
    pw = sync_playwright().start()
    return pw.chromium.launch(args=[f"--host-resolver-rules=MAP *.{DOMAIN} 127.0.0.1, MAP {DOMAIN} 127.0.0.1"])
