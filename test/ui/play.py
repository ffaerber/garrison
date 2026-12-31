"""alice has an agent play a game with two players, and watches the film
(docs/stories.md, S12). Run by test/ui/run.sh play, from
test/e2e/scenarios/play.sh, which deploys the game taps of todo first."""

import re

from lib import OUT, Person, browser, check, done, section, until, url

GAME = url("taps.todo")
b = browser()
alice = Person(b, "alice")
FILM = re.compile(r"https://\S+/shots/[0-9a-f]{32}\.webm")


def film():
    return alice.page.locator("[data-testid=chat] video").last


def asked(text: str) -> bool:
    alice.talk("todo", "sentry", text)
    try:
        until(20, lambda: film().count() > 0)
        return True
    except AssertionError:
        return False


def played() -> bool:
    # Asked once more in plainer words: what counts is that it was played.
    return (asked(f"Try our game {GAME} with two players at once, before I send friends the link: each taps, and each must "
                  "see the other's points right away. Show me the film.")
            or asked(f"Use the tool play on {GAME} with the players Anna and Ben: each clicks Tap, and the other sees the "
                     "point. Then show me the film."))


def runs() -> bool:
    """The film loads and plays in her browser."""
    src = film().get_attribute("src") or ""
    assert FILM.fullmatch(src), src
    with open(f"{OUT}/film.txt", "w") as f:
        f.write(src)
    until(30, lambda: film().evaluate("v => v.readyState >= 1 && v.duration > 1 && v.videoWidth > 300"))
    film().evaluate("v => v.play()")
    until(20, lambda: film().evaluate("v => v.currentTime > 1"))
    alice.snap("film")
    return True


section("alice has the game played")
check("the sentry plays it and shows a film", played)
check("the film plays in the chat", runs)
done()
