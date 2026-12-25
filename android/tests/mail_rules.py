"""Isolated two-profile rules test. Start after search_setup.py --threads --both.

Requires the threads-test and folder-mail-test markers and -moves -idle -compose.
Verifies mailbox state by independent TLS connections to the loopback fixture.
"""

import argparse
import imaplib
import re
import ssl
import time
from pathlib import Path
from unittest.mock import patch

import account as a
from search_setup import HOST, READER, SECOND, inbox, preflight
from mail_actions import folder, gesture

RULES = "Правила писем"
ADDRESS = "delivery@example.test"
NEW = "Добавить правило"
SAVE = "Сохранить правило"
APPLY = "Применить к загруженным письмам"
BLOCK = "Добавить адрес"


def tap(title):
    a.tap(a.screen(title), title)


def scroll_to(title, down=True):
    for step in range(6):
        ui = a.wait("ожидался экран правил", lambda p: a.has(p, RULES) or a.has(p, "Название правила"))
        if a.has(ui, title):
            bounds = list(map(int, re.findall(r"-?\d+", a.label(ui, title).get("bounds"))))
            if bounds[3] - bounds[1] >= 32:
                return ui
        a.shell("input", "swipe", 420, 1300 if down else 560, 420, 560 if down else 1300, 420)
    raise AssertionError(f"не видно действие {title}")


def enter(label, text):
    with patch.dict(a.FIELDS, {label: ""}):
        ui = a.enter(a.screen(label), label, text)
        if "mInputShown=true" in a.shell("dumpsys", "input_method"):
            a.shell("input", "keyevent", "KEYCODE_BACK")
        return ui


def open_rules():
    a.tap(inbox(READER), "Папки")
    tap(RULES)
    ui = a.screen(NEW)
    a.check(a.has(ui, READER), "открыт другой профиль")


def add_rule():
    tap(NEW)
    enter("Название правила", "Orders")
    tap("Совпадает")
    enter("Значение", ADDRESS)
    save_to_archive()


def save_to_archive():
    a.tap(scroll_to("Перемещать в папку"), "Перемещать в папку")
    tap("Archive")
    ui = scroll_to(SAVE)
    a.check(a.has(ui, "Archive"), "не выбрана папка Archive")
    a.tap(ui, SAVE)
    a.screen(APPLY)
    a.step("Создано правило по точному адресу отправителя")


def counts(work, address):
    context = ssl.create_default_context(cafile=str(work / "ca.pem"))
    with imaplib.IMAP4_SSL(HOST, 1993, ssl_context=context, timeout=8) as client:
        client.login(address, a.VALID)
        values = []
        for folder in ("INBOX", "Archive", "Junk", "Sent", "Drafts", "Trash"):
            status, result = client.select(folder, readonly=True)
            a.check(status == "OK", f"не удалось проверить {folder}")
            values.append(int(result[0]))
        return tuple(values)


def verify(work, expected, address=READER):
    until = time.monotonic() + 40
    while True:
        current = counts(work, address)
        if current == expected:
            return
        if time.monotonic() > until:
            raise AssertionError(f"{address}: ожидалось {expected}, получено {current}")
        time.sleep(1)


def first_delivery(work):
    a.restart()
    open_rules()
    ui = scroll_to("1. Orders")
    a.check(a.has(ui, "Включено"), "правило не сохранилось")
    (work / "new-mail").touch(exist_ok=False)
    (work / "second" / "new-mail").touch(exist_ok=False)
    verify(work, (4, 4, 0, 1, 0, 0))
    verify(work, (2, 0, 0, 0, 0, 0), SECOND)
    a.step("После перезапуска новый отправитель попал в Archive только в первом ящике")


def history(work):
    tap("Включено")
    scroll_to("Выключено")
    (work / "new-mail-2").touch(exist_ok=False)
    verify(work, (5, 4, 0, 1, 0, 0))
    tap(a.BACK)
    tap(a.BACK)
    a.wait("письмо ещё не загружено", lambda p: a.has(p, "Новое письмо 2") and a.has(p, "Обновить почту"))
    open_rules()
    a.tap(scroll_to("Выключено"), "Выключено")
    a.tap(scroll_to(APPLY, False), APPLY)
    tap("Переместить по правилам")
    verify(work, (4, 5, 0, 1, 0, 0))
    a.step("Отключённое правило пропустило письмо. Отдельное подтверждение перенесло его из истории")


def block(work):
    a.tap(scroll_to(BLOCK), BLOCK)
    enter("Адрес отправителя", ADDRESS)
    tap("Добавить в список спама")
    scroll_to(ADDRESS)
    (work / "new-mail-3").touch(exist_ok=False)
    verify(work, (4, 5, 1, 1, 0, 0))
    verify(work, (2, 0, 0, 0, 0, 0), SECOND)
    a.step("Спам имеет приоритет над правилом. Черновики, отправленные и второй профиль не изменились")


def create_from_move(work):
    tap(a.BACK)
    tap(a.BACK)
    inbox(READER)
    folder("Archive")
    a.wait("не загружен учебный архив", lambda p: a.has(p, "Обновить почту") and a.has(p, "Архив 3"))
    gesture("Архив 3", "hold")
    tap("Переместить")
    a.tap(a.screen("Куда переместить?"), "Входящие")
    tap("Создать правила для этих отправителей")
    ui = a.screen("Также перенести в эту папку прежние письма этих отправителей")
    a.check(a.has(ui, "archive@example.test"), "другой адрес в подтверждении")
    a.tap(ui, "Также перенести в эту папку прежние письма этих отправителей")
    tap("Переместить")
    verify(work, (7, 2, 1, 1, 0, 0))
    verify(work, (2, 0, 0, 0, 0, 0), SECOND)
    a.step("Перенос одного письма создал правило. Вслед за ним перемещены только два письма того же отправителя")


def edit_rules(work):
    a.restart()
    ui = a.wait("не открыт тестовый ящик", lambda p: a.has(p, READER) and a.has(p, "Обновить почту"))
    a.open_section(ui, RULES)
    ui = scroll_to("Изменить правило")
    a.check(a.has(ui, "1. Orders"), "ожидалось сохранённое правило")
    a.tap(ui, "Изменить правило")
    tap("Домен")
    enter("Значение", "example.test")
    a.tap(scroll_to(SAVE), SAVE)
    ui = scroll_to("Ниже")
    a.check(a.has(ui, "1. Orders"), "не то правило")
    a.tap(ui, "Ниже")
    scroll_to("2. Orders")
    a.tap(scroll_to("Убрать из списка спама"), "Убрать из списка спама")
    a.wait("спам-адрес не снят", lambda p: a.has(p, RULES) and not a.has(p, "Убрать из списка спама"))
    (work / "new-mail-4").touch(exist_ok=False)
    verify(work, (7, 3, 1, 1, 0, 0))
    a.step("Изменены домен и порядок, снята блокировка. Новое письмо доставлено в Archive")
    scroll_to("Поиск правил", False)
    enter("Поиск правил", "Orders")
    ui = scroll_to("Удалить правило?")
    a.check(a.has(ui, "2. Orders") and not a.has(ui, "1. archive@example.test"), "фильтр правил")
    a.tap(ui, "Удалить правило?")
    a.tap(a.screen("Удалить"), "Удалить")
    a.screen("Подходящих правил нет")
    (work / "new-mail-5").touch(exist_ok=False)
    a.close_section(a.screen(RULES))
    a.wait("после удаления правило сработало", lambda p: a.has(p, "Новое письмо 5") and a.has(p, "Обновить почту"))
    verify(work, (8, 3, 1, 1, 0, 0))
    verify(work, (2, 0, 0, 0, 0, 0), SECOND)
    a.step("Поиск и удаление правила подтверждены. Следующее письмо осталось во входящих")


def test(work):
    a.check(preflight(work, threads=True, both=True) == 6, "нужны два профиля и папка Junk")
    a.check(not any(work.glob("new-mail*")), "нужен свежий тестовый сервер")
    open_rules()
    add_rule()
    first_delivery(work)
    history(work)
    block(work)
    create_from_move(work)
    edit_rules(work)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("fixture", type=Path)
    test(parser.parse_args().fixture)
