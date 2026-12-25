"""Combine two real IMAP sources on the isolated --threads fixture, then split them again."""

import argparse
from pathlib import Path

import account as a
from search_setup import READER, inbox, preflight


def tap(label):
    a.tap(a.screen(label), label)


def map_archive(old, new):
    tap("Back")
    tap("Account settings")
    tap("Mail profiles")
    ui = a.screen("Choose folders")
    a.check(a.has(ui, READER) and a.has(ui, "Current profile"), "не выбран учебный профиль")
    a.tap(ui, "Choose folders")
    ui = a.screen("Local name for Archive")
    a.check(a.has(ui, "Selected 5 of 5") and a.has(ui, "Connection verified"), "неожиданная почта")
    a.tap(ui, "Local name for Archive")
    ui = a.screen("Name in KotLetter")
    fields = [n for n in ui.iter("node") if n.get("class") == "android.widget.EditText"]
    a.check(len(fields) == 1 and fields[0].get("text") == old and a.has(ui, "Archive"),
            "исходная привязка Archive отличается от ожидаемой")
    a.tap(fields[0], "On device")
    a.wait("поле не в фокусе", lambda x: any(n.get("focused") == "true" and n.get("class") ==
           "android.widget.EditText" for n in x.iter("node")))
    a.shell("input", "keycombination", "-t", "90", "KEYCODE_CTRL_LEFT", "KEYCODE_A")
    a.shell("input", "text", new)
    ui = a.wait("новое локальное имя не введено", lambda x: any(n.get("text") == new and
                n.get("class") == "android.widget.EditText" for n in x.iter("node")))
    a.tap(ui, "Apply")
    tap("Save and sync")
    a.wait("не завершена загрузка", lambda x: a.has(x, READER) and a.has(x, "Refresh mail") and a.has(x, "Folders"))
    tap("Folders")
    return a.screen("Open folder Inbox")


def restore(work):
    preflight(work, threads=True)
    ui = a.screen("Open folder Inbox")
    a.check(a.has(ui, READER) and not a.has(ui, "Open folder Archive") and a.has(ui, "On device 7"),
            "ожидалась одна папка Входящие с семью письмами")
    a.check(sum(n.get("content-desc") == "Open folder Inbox" for n in ui.iter("node")) == 1,
            "повтор строки Входящие")
    a.step("Два источника, одна строка и общий счётчик")
    ui = map_archive("Inbox", "Archive")
    a.check(all(a.has(ui, s) for s in ["Open folder Archive", "On device 3 of 3", "On device 4 of 4"]),
            "исходные папки не восстановлены")
    tap("Back")
    tap("Account settings")
    tap("General")
    tap("Русский")
    a.close_section(a.screen("Основные"))
    inbox(READER)
    a.step("Восстановлены два отдельных источника со всеми письмами и русский интерфейс")


def test(work):
    a.check(preflight(work, threads=True) == 5, "нужен обычный набор из пяти папок")
    ui = a.open_section(inbox(READER), "Основные")
    a.tap(ui, "English")
    tap("Back")
    tap("Back")
    tap("Folders")
    ui = a.screen("Open folder Archive")
    a.check(a.has(ui, READER), "нужен тестовый профиль")
    map_archive("Archive", "Inbox")
    restore(work)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("fixture", type=Path)
    test(parser.parse_args().fixture)
