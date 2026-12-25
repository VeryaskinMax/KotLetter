"""Run after search_setup.py --threads --both with the parallel-test marker."""

import argparse
from pathlib import Path

import account as a
from profile_checks import CHECK, PROFILES, VERIFIED, bounds
from search_setup import EMAIL, READER, SECOND, inbox, preflight
from sync_queue import ACTIVE, events, until

EDIT = "Редактировать профиль"
ACTIONS = ("Выбор папок", CHECK, EDIT, "Удалить профиль")
PAUSE = "Приостановить"
STATUS = ("Обновляем почту", "Обновляем почту…")


def card_controls(ui, address):
    # Compose cards are layout containers with no accessibility node. Bound
    # each row by the two visible account titles, regardless of their order.
    other = SECOND if address == READER else READER
    top = bounds(a.label(ui, address))[1]
    next_top = bounds(a.label(ui, other))[1]
    bottom = next_top if next_top > top else bounds(ui)[3]
    controls = {}
    for node in ui.iter("node"):
        name = node.get("content-desc") or node.get("text")
        if name in (*ACTIONS, PAUSE, *STATUS):
            _, y, _, end = bounds(node)
            if top <= (y + end) // 2 < bottom and node.get("enabled") == "true":
                controls[name] = node
    return controls


def check_cards(ui, busy):
    a.check(not a.has(ui, "Текущий профиль"), "осталась отметка текущего профиля")
    a.check(not any(n.get("checked") == "true" for n in ui.iter("node")), "профиль помечен галочкой")
    for address in (READER, SECOND):
        controls = card_controls(ui, address)
        running = busy and address == READER
        a.check(any(s in controls for s in STATUS) == running, f"неверный статус {address}")
        a.check((PAUSE in controls) == running, f"неверная доступность паузы {address}")
        for name in ACTIONS:
            a.check((name in controls) != running, f"неверная доступность «{name}» для {address}")


def check_activity(work):
    preflight(work, threads=True, both=True)
    a.check((work / "parallel-test").is_file(), "нужен маркер parallel-test")
    inbox(READER)
    log = work / "server.log"
    offset = len(log.read_text().splitlines())
    hold = work / "pause-reader"
    hold.touch(exist_ok=False)
    try:
        # Auto-sync shows Pause. A manual refresh has its own Cancel action.
        a.restart()
        until(lambda: "LOGIN_START reader" in events(log, offset), "нет проверки первого ящика")
        until(lambda: "LOGIN_END second" in events(log, offset), "нет проверки второго ящика")
        ui = a.open_section(a.screen(ACTIVE), PROFILES)
        a.check(a.has(ui, READER) and a.has(ui, SECOND), "нужны обе карточки профилей")
        check_cards(ui, busy=True)
        # A decorative Canvas check mark is invisible to UI Automator.
        (work / "profile-activity.png").write_bytes(a.adb("exec-out", "screencap", "-p"))
        a.tap(card_controls(ui, SECOND)[EDIT], EDIT)
        ui = a.screen("Сохранить профиль")
        email = a.field(ui, EMAIL)
        a.check(email is not None and email.get("text") == SECOND, "открыт другой профиль")
        a.check("LOGIN_END reader" not in events(log, offset), "первый ящик уже не занят")
        a.tap(ui, "Сохранить профиль")
        ui = a.screen(PROFILES)
        check_cards(ui, busy=True)
        start = len(log.read_text().splitlines())
        a.tap(card_controls(ui, SECOND)[CHECK], CHECK)
        ui = a.screen(VERIFIED)
        a.check("LOGIN_START second" in events(log, start) and "SMTP_AUTH_OK" in events(log, start),
                "не проверены оба сервера второго профиля")
        a.check("LOGIN_END reader" not in events(log, offset), "синхронизация прервалась")
        a.tap(ui, "Понятно")
        a.step("Пока первый профиль синхронизируется, второй сохранён и проверен")
    finally:
        hold.unlink(missing_ok=True)

    until(lambda: "LOGIN_END reader" in events(log, offset), "сервер не завершил проверку")
    ui = a.wait("не снята блокировка первого профиля", lambda p: a.has(p, PROFILES)
                and a.has(p, READER) and a.has(p, SECOND) and not a.has(p, PAUSE)
                and EDIT in card_controls(p, READER))
    check_cards(ui, busy=False)
    a.close_section(ui)
    inbox(READER)
    a.step("Оба профиля доступны после завершения синхронизации")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("fixture", type=Path)
    check_activity(parser.parse_args().fixture)
