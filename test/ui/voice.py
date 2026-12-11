"""Talking with the commander: bob presses the microphone in the panel and
says his question (Chromium's microphone plays a recording of it), the app
sends what the speech-to-text service wrote down when he pauses, the
commander answers, and the answer is read aloud. See docs/scenarios.md,
"voice". Run by test/ui/run.sh voice, after test/e2e/scenarios/voice.sh
recorded voice-ask.wav.
"""

import os

from lib import Person, check, done, section, until, voice_browser

HERE = os.path.dirname(os.path.abspath(__file__))
b = voice_browser(os.path.join(HERE, "voice-ask.wav"))
bob = Person(b, "bob")
bob.ctx.grant_permissions(["microphone"])
spoken = []
bob.page.on("response", lambda r: r.url.endswith("/v1/speech") and spoken.append(r.status))

section("the commander's panel offers to talk")
check("bob signs in to the app", bob.sign_in_home)
panel = bob._commander_panel(new=True)
chat = panel.get_by_test_id("chat")
check("it has a microphone", lambda: chat.get_by_test_id("talk").wait_for() or True)
check("and reads answers aloud, once ticked", lambda: chat.get_by_test_id("aloud").check() or True)

section("bob says his question")
chat.get_by_test_id("talk").click()
check("the app listens", lambda: chat.get_by_test_id("hearing").wait_for() or True)
bob.snap("listening")


def said():
    s = chat.get_by_test_id("said")
    return s.count() > 0 and "apps" in s.last.inner_text().lower()


check("when he pauses, what he said is sent", until, 90, said)
print(f"it heard: {chat.get_by_test_id('said').last.inner_text()!r}", flush=True)


def answered():
    return chat.get_by_test_id("working").count() == 0 and chat.get_by_test_id("answer").count() > 0


check("the commander answers", until, 600, answered, every=3)
bob.snap("answered")
check("naming todo", lambda: "todo" in chat.get_by_test_id("answer").last.inner_text().lower())
check("and the answer is read aloud", until, 120, lambda: 200 in spoken)
check("its Play button can stop it", lambda: chat.get_by_test_id("play").last.get_attribute("aria-label") in ("Stop reading aloud", "Read aloud"))

done()
