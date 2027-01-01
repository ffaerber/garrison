"""What the UI scenarios share: a browser per person, signed in through
Keycloak as they would, the pages of Garrison's app (its chats with the
agents too, and the changes people approve and merge), and checks reported
as the other steps report them (ok / FAIL). What people do with git, push
a commit, goes to the Git server's API as them.

Selectors of the app's pages live here, one helper each, so a change of
them means changing this file only.
"""

import base64
import hashlib
import hmac
import json
import os
import re
import socket
import ssl
import sys
import time
import traceback
import urllib.error
import urllib.request

from playwright.sync_api import Page, sync_playwright

DOMAIN = os.environ["DOMAIN"]
# The machine's address, where every name of the installation answers
# (test/ui/run.sh); 127.0.0.1 on the machine's own network.
GARRISON_IP = os.environ.get("GARRISON_IP") or "127.0.0.1"
_getaddrinfo = socket.getaddrinfo


def _resolve(host, *args, **kwargs):
    """Every name of the installation is the machine."""
    if isinstance(host, str) and (host == DOMAIN or host.endswith("." + DOMAIN)):
        host = GARRISON_IP
    return _getaddrinfo(host, *args, **kwargs)


socket.getaddrinfo = _resolve
PASSWORD = os.environ.get("PASSWORD", "12345678")  # the test people's
ADMIN_USER = os.environ["ADMIN_USER"]
ADMIN_PASSWORD = os.environ["ADMIN_PASSWORD"]
OUT = os.environ.get("OUT", "out")
GIT = f"https://git.garrison.{DOMAIN}"
HOME = f"https://garrison.{DOMAIN}"  # the setup and links to join; its pages send people to the app
APP = f"https://app.garrison.{DOMAIN}"  # the front end
API = f"https://api.garrison.{DOMAIN}"  # what the front end calls

os.makedirs(OUT, exist_ok=True)
failed = 0
shot = 0


def url(name: str) -> str:
    """The page of an app, named <name>.<unit>: https://<name>.<unit>.<domain>/."""
    return f"https://{name}.{DOMAIN}/"


# ---------- checks ----------

def attempt(name: str, fn, *args, **kwargs):
    """Runs fn as a first try that a plainer request may follow: ok if it
    returns something true; else "retry" with why, not counted as failed.
    The agents' checks retry once (AGENTS.md); only the retry counts."""
    try:
        out = fn(*args, **kwargs)
        if out is not False and out is not None:
            print(f"ok    {name}", flush=True)
            return out
        why = "not so"
    except Exception as e:  # noqa: BLE001 - a first try reports every failure
        why = str(e).strip().splitlines()[0][:300] if str(e).strip() else type(e).__name__
    print(f"retry {name}: {why}", flush=True)
    return None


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


# ---------- the Git server, to check what the pages did ----------

_ctx = ssl.create_default_context()
_ctx.check_hostname = False
_ctx.verify_mode = ssl.CERT_NONE
# The platform's key, which the Git server derives from the admin password
# (gitserver.KeyFrom).
_KEY = hmac.new(ADMIN_PASSWORD.encode(), b"garrison git v1", hashlib.sha256).hexdigest()


def git(path: str, method: str = "GET", body=None, as_: str = ""):
    """git(path, method, body, as_): the Git server's API (/v1) as the
    platform, or as the account as_: for checks, and for what a person does
    with git itself; never for what they do on a page."""
    req = urllib.request.Request(f"{GIT}/v1{path}", method=method,
                                 data=json.dumps(body).encode() if body is not None else None)
    req.add_header("Authorization", "Bearer " + _KEY)
    if as_:
        req.add_header("X-Garrison-As", as_)
    req.add_header("Content-Type", "application/json")
    try:
        with urllib.request.urlopen(req, context=_ctx, timeout=20) as r:
            data = r.read()
            return json.loads(data) if data[:1] in (b"{", b"[") else data.decode()
    except urllib.error.HTTPError as e:
        if e.code == 404:
            return None
        raise


def raw(org: str, repo: str, path: str, ref: str = "main"):
    return git(f"/repos/{org}/{repo}/raw/{path}?ref={ref}")


def change(org: str, repo: str, n: int) -> dict:
    """change(org, repo, n): the change, or {} if there is none."""
    return git(f"/repos/{org}/{repo}/changes/{n}") or {}


def changes(org: str, repo: str, state: str = "open"):
    """changes(org, repo, state): open, merged, closed or all."""
    return git(f"/repos/{org}/{repo}/changes?state={state}") or []


def merged_by(org: str, repo: str, n: int) -> str:
    """merged_by(org, repo, n): who merged the change, "" if nobody."""
    return (change(org, repo, n).get("merged") or {}).get("by", "")


def change_files(org: str, repo: str, n: int):
    return [f["path"] for f in git(f"/repos/{org}/{repo}/changes/{n}/files") or []]


def newest_change(org: str, repo: str, author: str, base: str = "main", file: str | None = None, after: int = 0):
    """The newest open change of org/repo by author into base, changing file."""
    for c in sorted(changes(org, repo), key=lambda c: -c["number"]):
        if c["number"] <= after or c["author"] != author or c["base"] != base:
            continue
        if file is None or file in change_files(org, repo, c["number"]):
            return c["number"]
    return None


def check_state(org: str, repo: str, n: int, context: str = "garrison/approval") -> str:
    """The state of a check on a change's head: success, pending, failure or ""."""
    sha = change(org, repo, n).get("head_sha", "")
    for c in (git(f"/repos/{org}/{repo}/checks/{sha}") if sha else None) or []:
        if c["context"] == context:
            return c["state"]
    return ""


def approval(org: str, n: int) -> str:
    """The garrison/approval check of a config change: success, pending, failure or ""."""
    return check_state(org, "config", n)


def unit_people(org: str, role: str) -> list:
    """unit_people(org, role): the unit's admins or members, as the Git server has them."""
    return (git(f"/units/{org}") or {}).get(role) or []


def git_fetch_works(user: str, secret: str, org: str, repo: str) -> int:
    """git_fetch_works(user, secret, org, repo): the status git gets asking
    for repo's refs with user and secret, as git clone would."""
    req = urllib.request.Request(f"{GIT}/{org}/{repo}.git/info/refs?service=git-upload-pack")
    req.add_header("Authorization", "Basic " + base64.b64encode(f"{user}:{secret}".encode()).decode())
    try:
        with urllib.request.urlopen(req, context=_ctx, timeout=20) as r:
            return r.status
    except urllib.error.HTTPError as e:
        return e.code


def push(person: str, org: str, repo: str, files: dict, message: str, branch: str = "main", new_branch: str = "") -> str:
    """push(person, org, repo, files, message, branch, new_branch): what
    git push does for person: one commit of files (path: text) on branch, or
    on new_branch made from it; returns the commit."""
    body = {"branch": branch, "message": message,
            "files": [{"path": p, "content": base64.b64encode(t.encode()).decode()} for p, t in files.items()]}
    if new_branch:
        body["new_branch"] = new_branch
    return git(f"/repos/{org}/{repo}/commits", "POST", body, as_=person)["sha"]


def open_change(person: str, org: str, repo: str, head: str, title: str, base: str = "main") -> int:
    """open_change(person, org, repo, head, title, base): person proposes head for base, as with git."""
    return git(f"/repos/{org}/{repo}/changes", "POST", {"head": head, "base": base, "title": title}, as_=person)["number"]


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

    def __init__(self, browser, name: str, password: str = PASSWORD, video: bool = False, size=(1400, 900)):
        self.name, self.password = name, password
        # With video, what the person sees is recorded, into out/video-<name>/
        # when the context closes.
        rec = {"record_video_dir": f"{OUT}/video-{name}", "record_video_size": {"width": size[0], "height": size[1]}} if video else {}
        # Dark, as Garrison's look is meant (its light variant is for
        # systems set to light): the walkthrough's pictures come from here.
        self.ctx = browser.new_context(ignore_https_errors=True, viewport={"width": size[0], "height": size[1]},
                                       color_scheme="dark", **rec)
        self.ctx.set_default_timeout(30_000)
        self.page: Page = self.ctx.new_page()
        self.page.goto = _steady(self.page.goto)
        # What failed in the person's browser goes into the log: the app said
        # only "Garrison cannot be reached", and no request had reached it.
        self.page.on("requestfailed", self._request_failed)
        self.page.on("console", self._console)
        self.page.on("pageerror", self._page_error)
        Person.all.append(self)

    def _request_failed(self, request):
        """A request of the app or its API that failed in the browser."""
        # A page that moves on cancels its own streams: ERR_ABORTED says nothing.
        if (APP in request.url or API in request.url) and "ERR_ABORTED" not in (request.failure or ""):
            print(f"browser {self.name}: {request.method} {request.url} failed: {request.failure}", flush=True)

    def _console(self, msg):
        """An error the app's page wrote to its console."""
        if msg.type == "error" and APP in (self.page.url or ""):
            print(f"browser {self.name}: console: {msg.text[:300]}", flush=True)

    def _page_error(self, error):
        """An error no code of the app's page caught: what it was drawing
        stays as it was, "Loading…" for one. That is a failure of its own,
        whatever the checks wait for."""
        global failed
        if (self.page.url or "").startswith(APP + "/"):
            failed += 1
            print(f"FAIL  a page of the app broke for {self.name}: {self.page.url}\n      {str(error)[:300]}", flush=True)

    def snap(self, what: str):
        """A screenshot of what the person sees now, into out/."""
        global shot
        shot += 1
        # Once the page has loaded: the app's pages after a click.
        p = self.page
        try:
            p.wait_for_load_state("networkidle", timeout=5_000)
        except Exception:  # noqa: BLE001 - the app keeps its feed's stream open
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

    def sign_in_home(self):
        """Signs in to Garrison: the bare domain sends the person to the
        app at app.garrison.<domain>, which names them; on their first visit, once
        their account in the Git server is made (first_visit)."""
        return self.first_visit()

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

    def change_lines(self, ns: str, repo: str, n: int) -> list:
        """Opens the change ns/repo#n in the app and shows its lines; returns
        the lines it adds, as the page shows them."""
        p = self.app(f"/c/{ns}/{repo}/{n}")
        p.locator("[data-testid=show-diff]").click()
        p.wait_for_selector("[data-testid=diff]", timeout=30_000)
        self.snap(f"the lines of {ns}/{repo}#{n}")
        return [t.lstrip("+ ") for t in p.locator("[data-testid=diff] tr.add td.text").all_inner_texts()]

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
        """Signs in to Garrison for the first time: until the members sync
        has made the person's account in the Git server, within a minute,
        the bare domain says so and reloads by itself; then the app opens."""
        p = self.page
        p.goto(f"{HOME}/")
        if p.locator("#username").count():
            self.keycloak()
        if p.locator("#again").count():
            self.snap("first visit")
        p.wait_for_selector("[data-testid=who]", timeout=120_000)
        self.snap("the app")
        return self.name in p.locator("[data-testid=who]").inner_text()

    # ---------- talking to the agents, in the app ----------

    def _chat_say(self, chat, text: str, seconds: float) -> str:
        """Says text in the chat (a locator of data-testid=chat) and waits
        for the agent's answer: the newest answer's text."""
        before = chat.get_by_test_id("answer").count()
        box = chat.get_by_test_id("chat-input")
        box.fill(text)
        box.press("Enter")
        self.snap("asked")

        def answered():
            return chat.get_by_test_id("working").count() == 0 and chat.get_by_test_id("answer").count() > before
        if not until(seconds, answered, every=3):
            raise AssertionError(f"no answer within {int(seconds)}s")
        self.snap("answered")
        return chat.get_by_test_id("answer").last.locator(".text").inner_text()

    def _commander_panel(self, new: bool):
        """The commander's panel beside the app's pages, opened (new: on a
        new chat). It waits for the page to show the panel or its toggle:
        the toggle lies under an open panel, so clicking it before the page
        drew the panel waited forever."""
        p = self.page
        if not p.url.startswith(APP + "/"):
            self.app("/")
        panel = p.get_by_test_id("commander")
        p.locator("[data-testid=commander], [data-testid=commander-toggle]").first.wait_for(timeout=30_000)
        if not panel.count():
            p.get_by_test_id("commander-toggle").click()
            panel.wait_for()
        if new:
            panel.get_by_role("button", name="New", exact=True).click()
        return panel

    def commander(self, text: str, new: bool = False, seconds: float = 600) -> str:
        """Asks the commander in the panel beside every page (new: in a new
        chat); its answer."""
        panel = self._commander_panel(new)
        return self._chat_say(panel.get_by_test_id("chat"), text, seconds)

    def commander_send(self, text: str, new: bool = False) -> bool:
        """Says text to the commander in the panel and does not wait for its
        answer: the turn goes on in the agent service."""
        panel = self._commander_panel(new)
        box = panel.get_by_test_id("chat-input")
        box.fill(text)
        box.press("Enter")
        panel.get_by_test_id("working").wait_for(timeout=60_000)
        self.snap("asked")
        return True

    def told(self, *texts: str) -> bool:
        """An agent told the person every text, in one of their chats."""
        for c in self.api_json("/v1/chats") or []:
            for m in (self.api_json(f"/v1/chats/{c['id']}") or {}).get("messages", []):
                if m["role"] == "agent" and all(t in m["text"] for t in texts):
                    return True
        return False

    def talk(self, unit: str, agent: str, text: str, new: bool = False, seconds: float = 600) -> str:
        """Asks a unit's agent on its page in the app (new: in a new chat);
        its answer."""
        p = self.page
        if f"/u/{unit}/{agent}" not in p.url:
            self.app(f"/u/{unit}/{agent}")
        if new:
            p.get_by_role("button", name="+ New chat", exact=True).click()
        chat = p.locator("main [data-testid=chat], .talk [data-testid=chat]").first
        return self._chat_say(chat, text, seconds)

    def next_steps(self) -> list[str]:
        """The next steps offered under the commander's last answer."""
        panel = self.page.get_by_test_id("commander")
        return [b.inner_text() for b in panel.get_by_test_id("next").get_by_role("button").all()]

    def may_talk_in(self, unit: str) -> bool:
        """The app offers the person the agents of unit."""
        if not self.page.url.startswith(APP + "/"):
            self.app("/")
        status = self.page.evaluate("url => fetch(url, {credentials: 'include'}).then(r => r.status)", f"{API}/v1/chats/agents?unit={unit}")
        return status == 200

    # ---------- tokens for git ----------

    def make_token(self, name: str) -> str:
        """Makes a token for git on the People page; returns its secret,
        which the page shows once."""
        p = self.app("/people")
        p.fill("input[name='token-name']", name)
        p.get_by_role("button", name="Make a token").click()
        p.wait_for_selector("[data-testid=token] code, [data-testid=token-error]", timeout=30_000)
        code = p.locator("[data-testid=token] code").first
        secret = code.inner_text()
        # The picture goes into the walkthrough: no token in it, not even one
        # of a machine that is thrown away.
        code.evaluate("e => { e.textContent = 'gt_' + '•'.repeat(40) }")
        self.snap(f"token {name}")
        return secret

    def delete_token(self, name: str) -> bool:
        """Deletes the token named name on the People page."""
        p = self.app("/people")
        row = p.locator("[data-testid=tokens] li", has_text=name).first
        row.wait_for(timeout=30_000)
        row.get_by_role("button", name="Delete").click()
        p.locator("[data-testid=tokens] li", has_text=name).first.wait_for(state="detached", timeout=30_000)
        return True

    # ---------- changes, in the app ----------

    def act_on(self, ns: str, repo: str, n: int, action: str) -> str:
        """Opens the change ns/repo#n in the app and clicks its button action
        (approve, merge or approve_merge); returns what the page then says
        (its notice, or its error), "" if it offers no such button."""
        label = {"approve": "Approve only", "merge": "Merge", "approve_merge": "Approve and merge"}[action]
        p = self.app(f"/c/{ns}/{repo}/{n}")
        p.locator(".actions").first.wait_for(timeout=30_000)
        button = p.locator(".actions button", has_text=re.compile(rf"^{re.escape(label)}$"))
        if not button.count():
            return ""
        button.first.click()
        p.wait_for_selector("[data-testid=notice], [data-testid=error]", timeout=90_000)
        self.snap(f"{action} of {ns}/{repo}#{n}")
        return p.locator("[data-testid=notice], [data-testid=error]").first.inner_text()

    def build_log(self, ns: str, repo: str, n: int) -> str:
        """Opens the change ns/repo#n in the app, follows its first build to
        the build's page and returns its log; "" while it has none."""
        p = self.app(f"/c/{ns}/{repo}/{n}")
        link = p.locator("[data-testid=builds] a").first
        try:
            link.wait_for(timeout=10_000)
        except Exception:
            return ""
        link.click()
        p.wait_for_selector("[data-testid=build]", timeout=30_000)
        if not p.locator("[data-testid=log]").count():
            return ""
        self.snap(f"build of {ns}/{repo}#{n}")
        return p.locator("[data-testid=log]").inner_text()

    def approve(self, ns: str, repo: str, n: int) -> bool:
        """Approves the change in the app; true once the Git server has it."""
        self.act_on(ns, repo, n, "approve")
        return any(r["author"] == self.name and r["state"] == "approved" for r in change(ns, repo, n).get("reviews") or [])

    def merge(self, ns: str, repo: str, n: int, seconds: float = 900) -> bool:
        """Merges the change in the app, again while its checks are posted
        after an approval; true once it is merged, which during its build is
        when that passed."""
        def merged():
            if change(ns, repo, n).get("state") != "merged":
                self.act_on(ns, repo, n, "merge")
            return change(ns, repo, n).get("state") == "merged"
        try:
            return until(seconds, merged, every=5)
        except AssertionError:
            return False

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


def browser(*args: str, domains: tuple = (), whole: bool = False):
    """Chromium, with every name of the installation on this machine, and
    those of domains, a unit's own; whole: not its headless shell, which
    shows no notifications."""
    pw = sync_playwright().start()
    rules = ", ".join(f"MAP *.{d} {GARRISON_IP}, MAP {d} {GARRISON_IP}" for d in (DOMAIN, *domains))
    args = [f"--host-resolver-rules={rules}", *args]
    if whole:
        # Its certificate is the test's: a service worker needs one the
        # browser trusts, or this.
        return pw.chromium.launch(channel="chromium", args=[*args, "--ignore-certificate-errors"])
    return pw.chromium.launch(args=args)


def voice_browser(wav: str):
    """Chromium whose microphone plays wav once, then is silent, and which
    plays audio without asking."""
    return browser("--use-fake-ui-for-media-stream", "--use-fake-device-for-media-stream",
                   f"--use-file-for-fake-audio-capture={wav}%noloop", "--autoplay-policy=no-user-gesture-required")
