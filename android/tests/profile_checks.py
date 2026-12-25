"""After sync_queue.py --add-extra, exercise settings on four local test accounts."""

import argparse
import re
import time
from pathlib import Path
from unittest.mock import patch

import account as a
from search_setup import READER, FOURTH, inbox, preflight
from sync_queue import events, until

LIMIT = "Синхронизация профилей"
COUNT = "Профилей одновременно"
ALL = "Все профили одновременно"
APPLY = "Применить"
PROFILES = "Почтовые профили"
CHECK = "Проверить"
VERIFIED = "Подключение к IMAP и SMTP проверено"


def bounds(node):
    return list(map(int, re.findall(r"-?\d+", node.get("bounds"))))


def scroll_to(ui, name, title):
    for _ in range(5):
        node = a.label(ui, name)
        if node is not None and bounds(node)[3] - bounds(node)[1] > 32:
            return ui
        a.shell("input", "swipe", 180, 1290, 180, 470, 400)
        ui = a.screen(title)
    raise AssertionError(f"не видно {name}")


def check_notice(work):
    scroll_to(a.open_section(inbox(READER), PROFILES), FOURTH, PROFILES)
    a.shell("input", "swipe", 180, 1290, 180, 470, 400)
    ui = a.screen(FOURTH)
    a.check(not a.has(ui, "Добавить профиль"), "нужна прокрутка списка профилей")

    def test_last(screen):
        top = bounds(a.label(screen, FOURTH))[1]
        nodes = [n for n in screen.iter("node") if n.get("text") == CHECK and bounds(n)[1] > top]
        a.check(len(nodes) == 1, "нет кнопки проверки последнего ящика")
        left, y, right, bottom = bounds(nodes[0])
        a.shell("input", "tap", (left + right) // 2, (y + bottom) // 2)

    log = work / "server.log"
    offset = len(log.read_text().splitlines())
    hold = work / "pause-fourth"
    hold.touch(exist_ok=False)
    try:
        test_last(ui)
        pending = a.screen("Проверяем IMAP и SMTP…")
        a.check(not a.has(pending, VERIFIED), "ложное подтверждение до входа")
    finally:
        hold.unlink()
    ui = a.screen(VERIFIED)
    a.check("LOGIN_START fourth" in events(log, offset) and "SMTP_AUTH_OK" in events(log, offset),
            "нужна успешная проверка обоих серверов")
    a.check(bounds(a.label(ui, FOURTH))[1] < bounds(a.label(ui, VERIFIED))[1] < 560,
            "результат не закреплён под заголовком с адресом проверенного ящика")
    a.check(not any(e.startswith("SMTP_DATA") for e in events(log, offset)), "проверка отправила письмо")
    a.tap(ui, "Понятно")
    ui = a.screen(FOURTH)
    a.check(not a.has(ui, VERIFIED), "результат не закрылся")
    # Drop the test SMTP route only. IMAP alone must never report success.
    a.adb("reverse", "--remove", "tcp:1465")
    try:
        test_last(ui)
        ui = a.screen("Не удалось подключиться. Проверьте сеть, адрес сервера и порт.")
        a.check(not a.has(ui, VERIFIED), "показан успех после ошибки SMTP")
    finally:
        a.adb("reverse", "tcp:1465", "tcp:1465")
    a.close_section(ui)
    a.step("Проверка четвёртого профиля, закреплённый результат, закрытие и отдельная ошибка SMTP")


def set_limit(value):
    title = "Основные"
    ui = scroll_to(a.open_section(inbox(READER), title), LIMIT, title)
    a.tap(ui, LIMIT)
    ui = a.screen(ALL)
    if value is None:
        a.tap(ui, ALL)
        ui = a.wait("числовое поле не скрыто", lambda p: a.has(p, APPLY) and not a.has(p, COUNT))
    else:
        if not a.has(ui, COUNT):
            a.tap(ui, ALL)
            ui = a.screen(COUNT)
        with patch.dict(a.FIELDS, {COUNT: str(value)}):
            ui = a.enter(ui, COUNT, str(value))
    a.tap(ui, APPLY)
    ui = a.screen(title)
    a.check(a.has(ui, "Все" if value is None else str(value)), "настройка не применилась")
    a.close_section(ui)
    inbox(READER)


def check_limit(work, expected):
    log = work / "server.log"
    offset = len(log.read_text().splitlines())
    hold = work / "pause-login"

    def starts():
        return [e.split()[1] for e in events(log, offset) if e.startswith("LOGIN_START ")]

    hold.touch(exist_ok=False)
    try:
        a.restart()
        until(lambda: len(starts()) >= expected, "не все профили стартовали")
        time.sleep(1)
        active = starts()
        a.check(len(active) == len(set(active)) == expected, f"неверное число подключений {active}")
        a.check(not any(e.startswith("LOGIN_END") for e in events(log, offset)), "сервер уже ответил")
        a.step(f"Одновременных проверок после перезапуска — {expected}. Профили {active}")
    finally:
        hold.unlink()
    until(lambda: events(log, offset).count("IDLE_READY true") >= 4, "очередь потеряла профиль")
    inbox(READER)


def check_live_limit(work):
    # Start a scheduled check while the picker is open. Applying “All” must
    # wake the existing job without restarting the two active connections.
    title = "Основные"
    ui = scroll_to(a.open_section(inbox(READER), title), LIMIT, title)
    a.tap(ui, LIMIT)
    ui = a.screen(ALL)
    a.check(a.field(ui, COUNT).get("text") == "2", "лимит 2 не сохранился")
    a.tap(ui, ALL)
    ui = a.wait("не выбран режим всех профилей", lambda p: a.has(p, APPLY) and not a.has(p, COUNT))
    log = work / "server.log"
    offset = len(log.read_text().splitlines())
    hold = work / "pause-login"

    def starts():
        return [line for line in events(log, offset) if line.startswith("LOGIN_START ")]

    hold.touch(exist_ok=False)
    try:
        result = a.shell("cmd", "jobscheduler", "run", "-f", a.PKG, 7401)
        a.check("Running job" in result, "системная проверка не запущена")
        until(lambda: len(starts()) >= 2, "нет первых двух проверок")
        a.check(len(starts()) == 2, "лимит изменился до подтверждения")
        a.tap(ui, APPLY)
        until(lambda: len(starts()) >= 4, "очередь не отреагировала на новый лимит")
        a.check(len(set(starts())) == len(starts()) == 4, "профили запущены повторно")
        a.check(not any(e.startswith("LOGIN_END") for e in events(log, offset)), "сервер уже ответил")
    finally:
        hold.unlink()
    until(lambda: events(log, offset).count("IDLE_READY true") >= 4, "не все проверки завершились")
    a.close_section(a.screen(title))
    a.step("Планировщик подхватил новый лимит во время проверки без повторного запуска профилей")
    set_limit(2)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("fixture", type=Path)
    work = parser.parse_args().fixture
    preflight(work, threads=True, both=True)
    a.check((work / "parallel-test").is_file(), "нужны четыре тестовых ящика")
    check_notice(work)
    for value in (3, None, 1, 2):
        set_limit(value)
        check_limit(work, value or 4)
    check_live_limit(work)
