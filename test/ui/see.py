"""One look at a page of the app, for the API scenarios' `see` (test/e2e/lib.sh,
with UI=1): SEE_WHO signs in, opens SEE_PAGE (a path of the app) and waits
until SEE_TEXT shows there. A screenshot of it goes to the scenario's shots.
Run by test/ui/run.sh see.
"""

import os

from lib import Person, browser, check, done

WHO, PAGE, TEXT = os.environ["SEE_WHO"], os.environ["SEE_PAGE"], os.environ["SEE_TEXT"]
b = browser()
who = Person(b, WHO)


def shows():
    p = who.app(PAGE)
    p.get_by_text(TEXT, exact=False).first.wait_for(timeout=60_000)
    who.snap(f"sees {PAGE}")
    return True


check(f"{WHO} sees it on {PAGE}: {TEXT}", shows)
done()
