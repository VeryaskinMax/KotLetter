"""Run after search_setup.py --threads --both on an isolated IMAP fixture."""

import argparse
import time
from pathlib import Path

import account as a
from search_setup import READER, SECOND, THIRD, FOURTH, add_profile, inbox, preflight, select_inbox

WAITING = "Ожидание синхронизации…"
REFRESH = "Обновить почту"
ACTIVE = "Идёт загрузка"


def events(log, offset):
    return log.read_text().splitlines()[offset:]


def until(check, reason):
    deadline = time.monotonic() + 20
    while not check():
        a.check(time.monotonic() < deadline, reason)
        time.sleep(0.1)


def check_parallel(work):
    # Hold every login until both profiles have visible active transfers.
    # A serialized implementation would strand the second one at this point.
    inbox(READER)
    log = work / "server.log"
    offset = len(log.read_text().splitlines())
    hold = work / "pause-login"
    hold.touch(exist_ok=False)
    try:
        a.restart()
        ui = a.screen(ACTIVE)
        a.check(a.has(ui, READER), "первый профиль не запустился")
        a.tap(ui, "Папки")
        select_inbox(SECOND)
        ui = a.screen(ACTIVE)
        a.check(a.has(ui, SECOND) and not a.has(ui, WAITING), "второй профиль не получил свободное место")
        a.check(not any(e.startswith("AUTH_OK") for e in events(log, offset)), "сервер уже ответил")
        a.tap(ui, "Загрузка почты")
        a.tap(a.screen("Приостановить"), "Приостановить")
    finally:
        hold.unlink()
    ui = a.screen("Возобновить")
    until(lambda: "IDLE_READY true" in events(log, offset), "пауза прервала и первый профиль")
    a.check("AUTH_OK 4" in events(log, offset), "первый ящик не синхронизировался")
    a.tap(ui, "Возобновить")
    a.tap(a.screen("Приостановить"), a.BACK)
    a.tap(inbox(SECOND), "Папки")
    select_inbox(READER)
    inbox(READER)
    a.step("Два активных профиля, независимая пауза и возобновление второго")


def setup_extra(work):
    a.check((work / "parallel-test").is_file(), "требуется сервер с маркером parallel-test")
    count = 6 if (work / "folder-mail-test").exists() else 5
    ui = inbox(READER)
    for address in (THIRD, FOURTH):
        a.open_section(ui, "Почтовые профили")
        a.tap(a.screen("Добавить профиль"), "Добавить профиль")
        ui = add_profile(address, pause=False, folder_count=count)
    a.tap(ui, "Папки")
    select_inbox(READER)
    inbox(READER)


def check_priority(work):
    # On a fresh launch the foreground check starts the selected account
    # followed by the others in stored order. Upgrade the last one by tapping.
    a.check((work / "parallel-test").is_file(), "требуется сервер с маркером parallel-test")
    inbox(READER)
    log = work / "server.log"
    offset = len(log.read_text().splitlines())

    def starts():
        return [e.split()[1] for e in events(log, offset) if e.startswith("LOGIN_START ")]

    first = work / "pause-reader"
    second = work / "pause-second"
    first.touch(exist_ok=False)
    second.touch(exist_ok=False)
    try:
        a.restart()
        until(lambda: len(starts()) >= 2, "нет двух одновременных подключений к IMAP")
        a.tap(a.screen(ACTIVE), "Папки")
        collapse = f"Свернуть профиль {READER}"
        a.tap(a.screen(collapse), collapse)
        select_inbox(FOURTH)
        ui = inbox(FOURTH)
        a.check(not a.has(ui, WAITING), "автоматическое ожидание должно быть скрыто")
        a.tap(ui, REFRESH)
        ui = a.screen(WAITING)
        a.check(not a.has(ui, REFRESH), "повторное обновление во время ожидания")
        # A periodic job arriving now must see the very same two occupied slots.
        result = a.shell("cmd", "jobscheduler", "run", "-f", a.PKG, 7401)
        a.check("Running job" in result, "системная проверка не запущена")
        until(lambda: ".InboxSyncJob " in a.shell("dumpsys", "activity", "services", a.PKG),
              "планировщик не запустил службу")
        a.check(sorted(starts()) == ["reader", "second"], "одновременно запущено больше двух проверок")
        second.unlink()
        until(lambda: "fourth" in starts() or "third" in starts(), "не занято свободное место")
        order = starts()
        a.check("fourth" in order and "third" not in order[:order.index("fourth")],
                "автоматическая проверка опередила ручную")
        until(lambda: "third" in starts(), "очередь потеряла автоматическую проверку")
        a.check("LOGIN_END reader" not in events(log, offset), "первая проверка закончилась до передачи места")
        inbox(FOURTH)
    finally:
        first.unlink(missing_ok=True)
        second.unlink(missing_ok=True)
    until(lambda: events(log, offset).count("IDLE_READY true") >= 4, "не все четыре профиля завершили проверку")
    until(lambda: ".InboxSyncJob " not in a.shell("dumpsys", "activity", "services", a.PKG),
          "системная проверка не завершилась")
    # A single IMAP check and a single read-only IDLE per profile.
    for name in ("reader", "second", "third", "fourth"):
        a.check(starts().count(name) == 2, f"лишний запуск профиля {name}")
    a.tap(inbox(FOURTH), "Папки")
    select_inbox(READER)
    inbox(READER)
    a.step("Два места, ручной запрос четвёртого ящика опередил третий, все четыре проверены")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("fixture", type=Path)
    parser.add_argument("--add-extra", action="store_true", help="подключить ещё два учебных профиля")
    parser.add_argument("--priority", action="store_true", help="проверить приоритет на четырёх профилях")
    args = parser.parse_args()
    preflight(args.fixture, threads=True, both=True)
    if not args.priority:
        check_parallel(args.fixture)
    if args.add_extra:
        setup_extra(args.fixture)
    if args.priority or args.add_extra:
        check_priority(args.fixture)
