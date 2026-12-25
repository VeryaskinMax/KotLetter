"""Check a temporary .dev Inbox after search_setup.py --threads.

Use a fresh synthetic IMAP fixture, with both reverse ports still connected.
The new editor is discarded before this test returns. Nothing is sent.
"""

import argparse
from pathlib import Path
from unittest.mock import patch

import account as a
from search_setup import READER, preflight


def visible(ui, address):
    # Compose exposes the row button and its label separately. The sender
    # already appears once in the From line. Ignore text inside edit fields.
    count = sum(node.get("class") == "android.widget.TextView" and node.get("text") == address
                for node in ui.iter("node"))
    return count > (1 if address == READER else 0)


def test(work):
    preflight(work, threads=True)
    ui = a.screen(READER)
    a.check(a.has(ui, "Финальный макет") and a.has(ui, a.FIRST), "нужны тестовые входящие")
    english = a.has(ui, "Compose")
    new, title, to, cc, discard, confirm = (
        ("Compose", "New message", "To", "Cc", "Delete draft", "Delete")
        if english else ("Написать", "Новое письмо", "Кому", "Копия", "Удалить черновик", "Удалить")
    )
    first, second = "hello@example.test", "design@example.test"
    a.tap(ui, new)
    ui = a.screen(title)
    a.check(a.has(ui, READER) and all(a.field(ui, label) is not None and not a.field(ui, label).get("text")
                                       for label in (to, cc)), "нужен новый редактор тестового ящика")
    with patch.dict(a.FIELDS, {to: "", cc: ""}):
        a.enter(ui, to, "hello")
        a.tap(a.screen(first), first)
        ui = a.wait("не выбран адрес из списка", lambda p: a.field(p, to) is not None
                    and a.field(p, to).get("text") == first and not visible(p, first))
        a.step("Адрес в «Кому» добавлен нажатием")
        a.enter(ui, cc, "example")
        ui = a.screen(second)
        a.check(visible(ui, second), "не видно кнопки адресата")
        a.check(not visible(ui, first) and not visible(ui, READER), "уже выбранный или собственный адрес")
        a.shell("input", "keyevent", "KEYCODE_DPAD_DOWN", "KEYCODE_ENTER")
        ui = a.wait("не выбрана первая подсказка с клавиатуры", lambda p: a.field(p, cc) is not None
                    and a.field(p, cc).get("text") == second and not visible(p, second))
        a.check(a.field(ui, to).get("text") == first, "подменён получатель")
        a.step("Копия без дублей, приоритет исходящих и выбор с клавиатуры")
    if not a.has(ui, discard):
        a.shell("input", "swipe", 490, 1730, 490, 650, 400)
    a.tap(a.screen(discard), discard)
    a.tap(a.screen(confirm), confirm)
    a.screen(new)
    a.step("Тестовый черновик закрыт без отправки")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("fixture", type=Path)
    test(parser.parse_args().fixture)
