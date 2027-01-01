"""alice sends a receipt in the chat (docs/stories.md, S10, 8). Run by
test/ui/run.sh photos, from test/e2e/scenarios/photos.sh, in two parts
(UI_PART): blind, where no model looks at pictures, and sees, where one does.
"""

import os
import re
from urllib.parse import urlparse

from lib import OUT, Person, browser, check, done, section

ASK = "What did I spend here in all, and what was the most expensive?"
LINES = [("KNIVES", "12.90"), ("PAPER", "6.40"), ("BAGS 200 PCS", "15.50"), ("TOTAL EUR", "34.80")]
b = browser()
alice = Person(b, "alice")


def receipt() -> bytes:
    """A photo of a receipt: paper on a table, a little askew."""
    rows = "".join(f"<div style='display:flex;justify-content:space-between'><span>{a}</span><span>{c}</span></div>" for a, c in LINES)
    p = alice.ctx.new_page()
    p.set_viewport_size({"width": 2400, "height": 1800})
    p.set_content("<body style='margin:0;background:#8a6a48'><div style='margin:260px 500px;width:1100px;padding:70px;background:#fbf9f2;"
                  f"color:#333;font:64px monospace;transform:rotate(-5deg)'>CORNER SHOP<br>02.01.2027 17:42<br><br>{rows}</div>")
    shot = p.screenshot(type="jpeg", quality=85)
    p.close()
    return shot


def send(text: str) -> str:
    """alice adds the photo to her message with the camera button's picker."""
    p = alice.app("/u/todo/operator")
    p.get_by_role("button", name="+ New chat", exact=True).click()
    chat = p.locator("main [data-testid=chat], .talk [data-testid=chat]").first
    chat.get_by_test_id("pictures").set_input_files({"name": "receipt.jpg", "mimeType": "image/jpeg", "buffer": receipt()})
    chat.get_by_test_id("to-send").locator("img").wait_for(timeout=30_000)
    alice.snap("a receipt to send")
    return alice.talk("todo", "operator", text)


def has(text: str, number: str) -> bool:
    return number in text.replace(",", ".")


def kept() -> bool:
    """Reloaded, the chat still shows the picture; its address is noted."""
    p = alice.page
    p.reload()
    img = p.locator("[data-testid=said] img").last
    img.wait_for(timeout=30_000)
    p.wait_for_function("() => [...document.querySelectorAll('[data-testid=said] img')].at(-1).naturalWidth > 300", timeout=30_000)
    path = urlparse(img.get_attribute("src")).path
    with open(f"{OUT}/picture.txt", "w") as f:
        f.write(path)
    return bool(re.fullmatch(r"/v1/chats/\d+/pictures/\w+", path))


if os.environ.get("UI_PART") == "blind":
    section("a receipt, and no model that sees")
    answer = check("the operator answers", send, ASK) or ""
    print(f"it said: {answer[:300]!r}", flush=True)
    check("it makes no total up", lambda: bool(answer) and not re.search(r"\d+[.,]\d\d\b", answer))
else:
    section("a receipt, and a model that sees")
    answer = check("the operator answers", send, ASK) or ""
    print(f"it said: {answer[:300]!r}", flush=True)
    check("with the total", has, answer, "34.80")
    check("and the most expensive, the bags", lambda: "bag" in answer.lower() and has(answer, "15.50"))
    more = check("asked on, it knows the rest", alice.talk, "todo", "operator", "And the paper? What did that cost, and on which day was I there?") or ""
    print(f"it said: {more[:300]!r}", flush=True)
    check("the paper's price and the day", lambda: has(more, "6.40") and bool(re.search(r"2027|january|\b0?2\.0?1\b", more.lower())))
    check("the picture stays in the chat", kept)
done()
