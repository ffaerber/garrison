"""install.py: a person installs Garrison from the install image's page
(installer/image): the code of the machine's screen, the disk, the names, and
at the end the keys. On the computer that runs the tests, from test/vm/vm.sh:
ADDRESS, NAME, DOMAIN, EMAIL and CODE say what to type. The keys go to
/out/keys.zip, the installer's output to /out/output.log, and a picture of
each page to /shots.
"""
import os
import sys
import time

from playwright.sync_api import Error, sync_playwright

env = os.environ
page_url = f"https://{env['ADDRESS']}:8443/"
start = time.time()
shot_number = 0


def say(text):
    s = int(time.time() - start)
    print(f"  [{s // 60}m{s % 60:02}s] {text}", flush=True)


def check(name, ok):
    print(("ok    " if ok else "FAIL  ") + name, flush=True)
    if not ok:
        sys.exit(1)


def snap(page, name):
    global shot_number
    shot_number += 1
    page.screenshot(path=f"/shots/{shot_number:03}-install-{name}.png", full_page=True)


with sync_playwright() as p:
    browser = p.chromium.launch()
    page = browser.new_context(ignore_https_errors=True, accept_downloads=True, color_scheme="dark",
                               timezone_id="Europe/Berlin", viewport={"width": 1400, "height": 900}).new_page()
    while True:
        try:
            page.goto(page_url, timeout=5000)
            break
        except Error:
            if time.time() - start > 300:
                check("the machine starts from the image and shows its page", False)
            time.sleep(2)
    say("the page is there")
    page.fill("[name=code]", "AAAA-AAAA")
    page.click("button")
    check("a wrong code is refused", page.locator(".problem").count() == 1 and page.locator("[name=domain]").count() == 0)
    snap(page, "code")
    page.fill("[name=code]", env["CODE"])
    page.click("button")
    page.wait_for_selector("[name=domain]")
    check("the right one opens it", True)

    check("it lists the machine's disk, and not the stick", page.locator("[name=system]").count() == 1)
    check("the browser's time zone is filled in", page.input_value("[name=timezone]") == "Europe/Berlin")
    page.check("[name=system]")
    check("an empty disk needs no word", not page.is_visible("#erase"))
    page.fill("[name=name]", env["NAME"])
    page.fill("[name=domain]", env["DOMAIN"])
    page.fill("[name=email]", env["EMAIL"])
    page.fill("[name=timezone]", "UTC")  # what the routines' schedules are tested in
    check("Garrison's own certificate is chosen, and nothing of Let's Encrypt asked", page.is_checked("[name=certificate][value=own]") and not page.is_visible("#acme"))
    page.check("[value=letsencrypt]")
    check("Let's Encrypt asks for the DNS provider", page.is_visible("[name=provider]") and page.is_visible("[name=credentials]"))
    page.check("[value=own]")
    snap(page, "questions")
    page.click("text=Erase the disks and install")
    say("sent")

    title, output = "", ""
    while page.locator("#download").count() == 0:
        try:
            now = page.inner_text("h1", timeout=3000)
            if page.locator("#log").count():
                output = page.inner_text("#log", timeout=3000) or output
            if now != title:
                title = now
                say(title)
            if title == "Installing Garrison" and "Generating secrets" in output and not os.path.exists("/out/pictured"):
                open("/out/pictured", "w").close()
                snap(page, "installing")
            if page.locator("#problem").count() and page.is_visible("#problem"):
                snap(page, "failed")
                print(output[-6000:])
                check("Garrison installs: " + page.inner_text("#problem"), False)
        except Error:
            pass  # the page is loading itself anew
        if time.time() - start > 2700:
            print(output[-6000:])
            check("Garrison is installed within 45 minutes", False)
        time.sleep(1)
    say("installed")
    with open("/out/output.log", "w") as f:
        f.write(output + "\n")
    print(output)
    check("the output shows no key", "AGE-SECRET-KEY" not in output)
    snap(page, "keys")
    with page.expect_download() as d:
        page.click("#download")
    os.umask(0o077)
    d.value.save_as("/out/keys.zip")
    page.check("[name=kept]")
    page.click("text=Close this page and open")
    page.wait_for_selector("#link")
    check("it leads on to Garrison's setup", page.get_attribute("#link", "href").startswith(f"https://garrison.{env['DOMAIN']}/setup?token="))
    snap(page, "done")
    for _ in range(60):
        try:
            page.goto(page_url, timeout=5000)
        except Error:
            break
        time.sleep(2)
    else:
        check("the page is gone afterwards", False)
    check("the page is gone afterwards", True)
    browser.close()
