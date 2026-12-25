"""UI operations on reader@example.test with imap_fixture.go -compose -moves only.

Start from the three unread synthetic letters in Archive. Pass the temporary
fixture directory. All verification reads the loopback IMAP with EXAMINE.
"""

import imaplib
import re
import ssl
import sys
import time
from pathlib import Path

import account as a


def tap(text):
    a.tap(a.screen(text), text)


def folder(name):
    tap("Папки")
    tap("Открыть папку " + name)


def gesture(text, kind):
    root = a.screen(text)
    a.check(a.has(root, "reader@example.test"), "требуется тестовый профиль")
    a.check(a.has(root, "Обновить почту"), "дождитесь синхронизации")
    node = a.label(root, text)
    l, t, r, b = map(int, re.findall(r"\d+", node.get("bounds")))
    y = (t + b) // 2
    x = (l + r) // 2
    if kind == "hold":
        a.shell("input", "swipe", x, y, x, y, 800)
    else:
        start, end = (230, 880) if kind == "right" else (860, 170)
        a.shell("input", "swipe", start, y, end, y, 320)


def verify(work, archive, trash, read=(), flagged=()):
    context = ssl.create_default_context(cafile=str(work / "ca.pem"))
    deadline = time.monotonic() + 28
    while time.monotonic() < deadline:
        state = {}
        with imaplib.IMAP4_SSL("127.0.0.1", 1993, ssl_context=context, timeout=8) as client:
            client.login("reader@example.test", a.VALID)
            for box in ["Archive", "Trash"]:
                a.check(client.select(box, readonly=True)[0] == "OK", "EXAMINE")
                ids = client.uid("search", None, "ALL")[1][0].split()
                for uid in ids:
                    parts = client.uid("fetch", uid, "(FLAGS BODY.PEEK[TEXT])")[1]
                    meta, raw = next(item for item in parts if isinstance(item, tuple))
                    n = int(re.search(rb"Archive message (\d+)", raw)[1])
                    a.check(n not in state, "дубликат")
                    state[n] = (box, a.SEEN in meta, a.FLAGGED in meta)
        expected = {n: (box, n in read, n in flagged)
                    for box, nums in [("Archive", archive), ("Trash", trash)] for n in nums}
        if state == expected:
            a.step(f"IMAP {state}")
            a.screen("Обновить почту")
            return
        time.sleep(.6)
    raise AssertionError(f"IMAP {state} expected {expected}")


def group(action):
    gesture("Архив 1", "hold")
    a.tap(a.screen("Выбрано писем · 1"), "Архив 2")
    a.tap(a.screen("Выбрано писем · 2"), action)


def test(work):
    a.check("READY 127.0.0.1:1993" in (work / "server.log").read_text(), "нет сервера")
    verify(work, [1, 2, 3], [])
    gesture("Архив 3", "right")
    verify(work, [1, 2, 3], [], [3])
    group("Отметить как важное")
    verify(work, [1, 2, 3], [], [3], [1, 2])
    group("Отметить прочитанным")
    verify(work, [1, 2, 3], [], [1, 2, 3], [1, 2])
    gesture("Архив 3", "left")
    a.tap(a.screen("Переместить в корзину?"), "Отмена")
    verify(work, [1, 2, 3], [], [1, 2, 3], [1, 2])
    group("В корзину")
    a.tap(a.screen("Переместить в корзину?"), "В корзину")
    verify(work, [3], [1, 2], [1, 2, 3], [1, 2])
    folder("Корзина")
    group("Переместить")
    a.tap(a.screen("Куда переместить?"), "Archive")
    a.tap(a.screen("Переместить письма?"), "Переместить")
    verify(work, [1, 2, 3], [], [1, 2, 3], [1, 2])
    folder("Входящие")


if __name__ == "__main__":
    test(Path(sys.argv[1]))
