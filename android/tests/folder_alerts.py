"""Two synthetic profiles after search_setup.py --threads --both, with -idle.

Use a fresh folder-mail-test fixture and grant POST_NOTIFICATIONS to .dev.
Never use an actual mailbox or inspect notification contents.
"""

import argparse
import re
import time
from pathlib import Path

import account as a
from mail_alerts import wait_for
from search_setup import READER, SECOND, select_inbox, inbox, preflight

TOGGLE = "Уведомления о новых письмах"
REFRESH = "Обновить почту"


def checked(ui):
    for node in ui.iter("node"):
        if node.get("checkable") == "true" and a.has(node, TOGGLE):
            return node.get("checked") == "true"
    return None


def subscribe(who):
    ui = inbox(who)
    ui = a.open_section(ui, "Основные")
    for _ in range(4):
        if checked(ui) is not None and a.has(ui, who):
            break
        a.shell("input", "swipe", 510, 1740, 510, 934, 440)
        ui = a.screen("Основные")
    a.check(a.has(ui, who) and checked(ui) is not None, "нет настройки тестового профиля")
    if not checked(ui):
        a.tap(ui, TOGGLE)
        ui = a.wait("подписка не включилась", lambda p: checked(p) is True)
    a.check(not a.has(ui, "Настройки уведомлений Android"), "канал выключен")
    a.close_section(ui)
    a.tap(inbox(who), REFRESH)
    time.sleep(1.4)
    inbox(who)


def switch(who):
    a.tap(a.screen("Папки"), "Папки")
    select_inbox(who)
    inbox(who)


def alerts():
    profiles = {}
    for key in a.shell("cmd", "notification", "list").splitlines():
        fields = key.strip().split("|")
        if len(fields) < 5 or fields[1:3] != [a.PKG, "7403"]:
            continue
        match = re.fullmatch(r"inbox_arrivals/([a-f0-9-]{36})/1/(\d+)/-?\d+", fields[3])
        a.check(match, "неизвестный ключ уведомления")
        profiles.setdefault(match[1], []).append(int(match[2]))
    return sorted(sorted(ids) for ids in profiles.values())


def test(work):
    a.check((work / "folder-mail-test").is_file(), "нет режима проверки папок")
    preflight(work, threads=True, both=True)
    a.check("android.permission.POST_NOTIFICATIONS: granted=true" in
            a.shell("dumpsys", "package", a.PKG), "нет разрешения у тестовой сборки")
    subscribe(READER)
    switch(SECOND)
    subscribe(SECOND)
    switch(READER)
    a.check(not alerts(), "оповещение о старом письме")
    a.step("Подписаны два ящика, история не вызвала уведомлений")

    def deliver(*markers):
        for folder in [work, work / "second"]:
            for name in markers:
                (folder / ("new-mail" + name)).touch(exist_ok=False)

    # Test exclusions on their own. Notification keys use UIDVALIDITY and
    # UID, both of which can coincide across completely different folders.
    deliver("-sent", "-trash", "-drafts", "-junk")
    wait_for("нет доставки в системные папки",
             lambda: (work / "server.log").read_text().count("FOLDER_DELIVERY ") >= 8)
    a.tap(inbox(READER), REFRESH)
    time.sleep(1.5)
    switch(SECOND)
    time.sleep(1.5)
    switch(READER)
    a.check(not alerts(), "уведомление из исключённой папки")
    a.step("Ни одно из восьми писем в исключённых папках не вызвало уведомление")
    deliver("-archive")
    wait_for("нет доставки в архивы",
             lambda: (work / "server.log").read_text().count("FOLDER_DELIVERY ") >= 10)
    a.tap(inbox(READER), REFRESH)
    wait_for("не оповещён первый архив", lambda: [44] in alerts())
    switch(SECOND)
    wait_for("ожидаются два архива", lambda: alerts() == [[1], [44]])
    a.step("Уведомления из двух архивов разделены по профилям")
    switch(READER)
    deliver("")
    wait_for("ожидаются две группы с архивом и входящим", lambda: alerts() == [[1, 2], [5, 44]])
    a.step("После доставки во Входящие ровно по два уведомления в каждом ящике")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("fixture", type=Path)
    test(parser.parse_args().fixture)
