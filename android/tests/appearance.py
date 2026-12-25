"""Check menu navigation and persistence on a fresh .dev --threads fixture.

Run directly after search_setup.py --threads in the Russian test Inbox.
This test never opens or changes a message. It restores Russian/System.
"""

import argparse
from pathlib import Path

import account as a
from search_setup import READER, inbox, preflight


def selected(ui, title):
    # Radio buttons expose "checked". Some accessibility bridges also set "selected".
    return any((n.get("checked") == "true" or n.get("selected") == "true") and a.has(n, title)
               for n in ui.iter("node"))


def chosen(*labels):
    return a.wait("не выбран режим " + ", ".join(labels),
                  lambda p: all(selected(p, name) for name in labels))


def test(work):
    preflight(work, threads=True)
    ui = a.open_section(inbox(READER), "Основные")
    a.check(selected(ui, "Русский") and selected(ui, "Системная"), "нужны исходные настройки теста")
    a.tap(ui, "Тёмная")
    a.tap(chosen("Тёмная", "Русский"), "English")
    ui = chosen("Dark", "English")
    a.check(all(a.has(ui, key) for key in ("General", "Language", "Theme")), "перевод основных настроек")
    a.shell("input", "keyevent", "KEYCODE_BACK")
    ui = a.screen("Settings")
    a.check(all(a.has(ui, key) for key in ("General", "Mail profiles", "Privacy", "Diagnostics")),
            "возврат из раздела или язык меню")
    a.tap(ui, "Mail profiles")
    ui = a.screen("IMAP and SMTP profiles")
    a.check(a.has(ui, READER) and not a.has(ui, "Set up sending"), "лишняя настройка SMTP или другой профиль")
    a.tap(ui, "Back")
    a.tap(a.screen("Settings"), "Back")
    a.screen("Account settings")
    a.step("Список разделов, оба способа возврата, смена языка без потери текущего раздела")
    a.restart()
    ui = a.screen("Account settings")
    a.check(a.has(ui, READER) and a.has(ui, "Inbox"), "заголовок входящих после перезапуска")
    a.tap(ui, "Account settings")
    a.tap(a.screen("General"), "General")
    a.tap(chosen("Dark", "English"), "Light")
    a.tap(chosen("Light"), "System")
    a.tap(chosen("System"), "Русский")
    a.close_section(chosen("Системная", "Русский"))
    inbox(READER)
    a.step("Тёмная тема и язык сохраняются. Восстановлены русский язык и системная тема")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("fixture", type=Path)
    test(parser.parse_args().fixture)
