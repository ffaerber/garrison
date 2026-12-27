"""join.py: a person has a second machine join a Garrison from the install
image's page: the code, the main machine's keys, a name and the disk. On the
computer that runs the tests, from test/vm/vm.sh (vm_join): ADDRESS, NAME and
CODE say what to type, TAKEN is the main machine's name, /out/keys.zip its
keys. A picture of each page goes to /shots.
"""
import os
import sys
import time

from playwright.sync_api import Error, sync_playwright

env = os.environ
page_url = f"https://{env['ADDRESS']}:8443/"
start = time.time()


def check(name, ok):
    print(("ok    " if ok else "FAIL  ") + name, flush=True)
    if not ok:
        sys.exit(1)


with sync_playwright() as p:
    browser = p.chromium.launch()
    page = browser.new_context(ignore_https_errors=True, color_scheme="dark", viewport={"width": 1400, "height": 900}).new_page()
    while True:
        try:
            page.goto(page_url, timeout=5000)
            break
        except Error:
            if time.time() - start > 300:
                check("the second machine starts from the image and shows its page", False)
            time.sleep(2)
    page.fill("[name=code]", env["CODE"])
    page.click("button")
    page.wait_for_selector("[name=what]")
    page.check("[value=join]")
    check("one that joins is asked for no domain", not page.is_visible("[name=domain]") and page.is_visible("[name=keys]"))
    page.set_input_files("[name=keys]", "/out/keys.zip")
    page.check("[name=system]")
    page.fill("[name=name]", env["TAKEN"])
    page.screenshot(path="/shots/001-join-questions.png", full_page=True)
    page.click("text=Erase the disks and install")
    page.wait_for_selector("#problem:not([hidden])", timeout=180_000)
    why = page.inner_text("#problem")
    check(f"the main machine's name is refused: {why}", "already" in why)
    page.click("text=Try again")
    page.wait_for_selector("[name=what]")
    check("the keys need not be chosen again", page.is_checked("[value=join]") and page.is_visible("text=is still here"))
    page.fill("[name=name]", env["NAME"])
    page.click("text=Erase the disks and install")
    deadline = time.time() + 600
    while page.inner_text("h1") != "The machine restarts, and joins":
        if page.is_visible("#problem"):
            print(page.inner_text("#log"))
            check("it joins: " + page.inner_text("#problem"), False)
        check("it restarts within 10 minutes", time.time() < deadline)
        time.sleep(1)
    page.screenshot(path="/shots/002-join-restarts.png", full_page=True)
    check("the page says that it joins, and where to look", "Storage page" in page.inner_text("#note"))
    browser.close()
