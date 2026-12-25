"""Exercise offline mail search in KotLetter Dev after search_setup.py.

Start in reader@example.test Inbox with both fixture port reverses removed.
Opens synthetic messages only. The draft check leaves one local draft with
no recipients. Repeating the test does not depend on message read status.
"""

import re
import time
from unittest.mock import patch

import account as a
from inbox import edit
from search_setup import READER, SECOND, select_inbox

SEARCH = "Поиск писем"
FILTERS = "Фильтры"
APPLY = "Применить"
OTHER = "Второй профиль"
DOMAIN = "example.test"


def offline():
    # Do not disconnect the device or change networking. Only the two
    # loopback endpoints configured by search_setup.py need to be absent.
    for line in a.adb("reverse", "--list").decode().splitlines():
        if line.strip():
            a.check(
                len(line.split()) >= 2 and line.split()[-2] not in {"tcp:1993", "tcp:1465"},
                "осталось перенаправление на локальный почтовый сервер",
            )


def inbox():
    return a.wait(
        "ожидаются входящие первого тестового ящика",
        lambda p: all(a.has(p, name) for name in [READER, "Входящие", "Папки", SEARCH, *a.SUBJECTS]),
    )


def enter_query(text):
    a.wait(
        "поле поиска не пустое или не получило фокус",
        lambda p: a.has(p, SEARCH) and edit(p) is not None
        and edit(p).get("focused") == "true" and not edit(p).get("text"),
    )
    a.shell("input", "text", text)
    a.shell("input", "keyevent", "KEYCODE_ENTER")


def results(query, total, *labels):
    return a.wait(
        f"не совпали результаты запроса «{query}» для {total} писем или подписи {labels}",
        lambda p: edit(p) is not None and edit(p).get("text", "") == query
        and a.has(p, f"Найдено {total}") and all(a.has(p, name) for name in labels),
    )


def reset_filters(ui):
    a.tap(ui, FILTERS)
    a.tap(a.screen("Фильтры поиска"), "Сбросить")
    return a.screen(APPLY)


def test():
    a.check(
        a.PKG == "ru.kotletter.android.dev" and re.fullmatch(r"emulator-\d+", a.DEVICE)
        and a.shell("getprop", "ro.boot.qemu.avd_name") == "KotLetter_API_37",
        "только KotLetter Dev на KotLetter_API_37",
    )
    offline()
    a.tap(inbox(), "Папки")
    menu = a.wait("нет второго профиля", lambda p: a.has(p, SECOND) and a.has(p, READER))
    a.check(a.has(menu, READER), "активен другой профиль")
    a.tap(menu, a.BACK)
    a.tap(inbox(), SEARCH)

    # Only the Archive bodies contain this word, never the sender or subject.
    enter_query("message")
    ui = results("message", 3, "Весь профиль", "Архив 1", "Архив 2", "Архив 3")
    a.tap(ui, "Папка")
    ui = a.screen("Писем не найдено")
    a.check(not a.has(ui, "Архив 1"), "в папке остались результаты из архива")
    a.tap(ui, "Очистить поиск")
    enter_query(DOMAIN)
    ui = results(DOMAIN, 3, *a.SUBJECTS)
    a.tap(ui, "Весь профиль")
    ui = results(DOMAIN, 6)
    a.tap(ui, "Все ящики")
    ui = results(DOMAIN, 7)
    a.step("Поиск по тексту письма и три области поиска без доступа к серверу")

    a.tap(ui, FILTERS)
    a.tap(a.screen("Фильтры поиска"), "Непрочитанные")
    a.tap(a.screen("Важные"), "Важные")
    a.tap(a.screen(APPLY), APPLY)
    ui = results(DOMAIN, 1, "План поездки")
    a.tap(reset_filters(ui), "С вложениями")
    a.tap(a.screen(APPLY), APPLY)
    # reader-test gives both mailboxes the same multipart body and IMAP UID.
    # The owner and subject still differ and both results must be retained.
    ui = results(DOMAIN, 2, "Встреча в пятницу", OTHER)
    a.tap(ui, "Очистить поиск")
    ui = results("", 2, "Встреча в пятницу", OTHER)
    a.step("Фильтры по прочтению, важности и вложениям, поиск без текста")

    # Both profiles have sender1@example.test with the same IMAP UID. Only
    # the second profile has the recipient and subject checked below.
    enter_query("sender1")
    ui = results("sender1", 2, "Встреча в пятницу", OTHER)
    ui = reset_filters(ui)
    recipient = "Получатель (Кому и Копия)"
    with patch.dict(a.FIELDS, {recipient: SECOND}):
        ui = a.enter(ui, recipient, SECOND)
    a.tap(ui, APPLY)
    ui = results("sender1", 1, OTHER)
    a.tap(ui, OTHER)
    ui = a.wait(
        "открыто другое письмо или другой ящик",
        lambda p: edit(p) is None and all(a.has(p, value) for value in
            [OTHER, "sender1@example.test", "Сервис", a.BACK]),
    )
    a.tap(ui, a.BACK)
    ui = results("sender1", 1, OTHER, f"Кому {SECOND}")
    a.tap(ui, a.BACK)
    # Opening a result switches the active account. Return to the initial
    # profile explicitly so the same test can be repeated from this screen.
    ui = a.wait(
        "не открылись входящие выбранного ящика",
        lambda p: all(a.has(p, name) for name in [SECOND, OTHER, "Входящие", "Папки"]),
    )
    a.tap(ui, "Папки")
    select_inbox(READER)
    inbox()
    offline()
    a.step("Письмо второго профиля, возврат к тому же запросу и во входящие первого ящика")


def folder_context():
    offline()
    a.tap(inbox(), "Непрочитанные")
    a.tap(a.screen("План поездки"), SEARCH)
    enter_query("sender1")
    ui = results("sender1", 1, "Встреча в пятницу")
    a.tap(ui, "Папка")
    ui = a.screen("Писем не найдено")
    a.check(a.has(ui, "Непрочитанные"), "не восстановлен фильтр папки")
    a.tap(ui, "Весь профиль")
    a.tap(results("sender1", 1), "Очистить поиск")
    enter_query("message")
    a.tap(results("message", 3), "Архив 1")
    ui = a.wait("письмо из другой папки", lambda p: a.has(p, "Archive") and a.has(p, "Архив 1"))
    a.tap(ui, a.BACK)
    a.tap(results("message", 3), "Папка")
    ui = a.screen("Писем не найдено")
    a.check(a.has(ui, "Входящие"), "изменилась исходная папка поиска")
    a.tap(ui, a.BACK)
    ui = a.screen("План поездки")
    a.check(a.has(ui, "Входящие") and not a.has(ui, "Встреча в пятницу"), "потерян фильтр папки")
    a.tap(ui, "Все")
    inbox()
    a.step("После чтения в архиве восстановлены исходная папка и её фильтр")


def select_results():
    offline()
    a.tap(inbox(), SEARCH)
    enter_query("message")
    ui = results("message", 3, "Архив 3")
    node = a.label(ui, "Архив 3")
    left, top, right, bottom = map(int, re.findall(r"\d+", node.get("bounds")))
    x, y = (left + right) // 2, (top + bottom) // 2
    a.shell("input", "swipe", x, y, x, y, 800)
    ui = a.screen("Выбрано писем · 1")
    a.check(a.has(ui, "Archive"), "выделение в неверной папке")
    a.tap(ui, "Архив 2")
    a.tap(a.screen("Выбрано писем · 2"), "Снять выделение")
    a.tap(results("message", 3), a.BACK)
    inbox()
    a.step("Выделены два найденных письма из архива без изменения исходной папки")


def local_draft():
    offline()
    a.tap(inbox(), "Написать")
    ui = a.screen("Новое письмо")
    token = f"offline{time.time_ns()}"
    values = {"Тема": "SearchDraft", "Текст письма": token}
    with patch.dict(a.FIELDS, values):
        for field, value in values.items():
            ui = a.enter(ui, field, value)
    a.tap(ui, "Сохранить черновик")
    a.tap(inbox(), SEARCH)
    enter_query(token)
    ui = results(token, 1, "SearchDraft", "Черновики")
    a.tap(ui, "Все ящики")
    ui = results(token, 1, "SearchDraft", f"Черновики · {READER}")
    a.tap(ui, "SearchDraft")
    ui = a.screen("Сохранить черновик")
    a.check(all(a.field(ui, key).get("text") == value for key, value in values.items()),
            "открыт другой черновик")
    a.tap(ui, "Сохранить черновик")
    a.tap(results(token, 1, "SearchDraft"), a.BACK)
    inbox()
    offline()
    a.step("Локальный черновик найден по тексту и открыт в редакторе")


if __name__ == "__main__":
    test()
    folder_context()
    select_results()
    local_draft()
