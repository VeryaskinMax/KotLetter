"""Prepare offline search data in an empty KotLetter Dev on KotLetter_API_37.

Run imap_fixture.go with -moves -compose and a reader-test marker in its
temporary directory. Install that directory's fixture.apk, reverse TCP 1993
and 1465 to the same host ports, launch the empty app and run
python3 search_setup.py /path/to/fixture. This does not clear any data.

For one online conversation profile, use a threads-test marker instead of
reader-test before starting the server. Add -idle for live deliveries and
run python3 search_setup.py --threads /path/to/fixture.

With -idle, also create folder-mail-test before starting the server to add
Junk and delivery triggers for all folders. Use --threads --both to keep
both test profiles online and return to the first Inbox.
"""

import argparse
import hashlib
import imaplib
import re
import ssl
import tempfile
from pathlib import Path
from unittest.mock import patch

import account as a

READER, SECOND = "reader@example.test", "second@example.test"
THIRD, FOURTH = "third@example.test", "fourth@example.test"
TEST_PROFILES = (READER, SECOND, THIRD, FOURTH)
HOST = "127.0.0.1"
EMAIL = "Адрес почты"
CHECK = "Проверить подключение"


def preflight(work, threads=False, both=False):
    work = work.resolve(strict=True)
    marker = "threads-test" if threads else "reader-test"
    a.check(
        work.is_dir()
        and any(p.resolve() in work.parents for p in (Path(tempfile.gettempdir()), Path("/tmp")))
        and (work / marker).is_file()
        and (work / "second").is_dir(),
        f"ожидается временный каталог imap_fixture.go с двумя ящиками и {marker}",
    )
    a.check(
        a.PKG == "ru.kotletter.android.dev"
        and re.fullmatch(r"emulator-\d+", a.DEVICE)
        and a.shell("getprop", "ro.boot.qemu.avd_name") in ("KotLetter_API_37", "KotLetter_QA_20"),
        "допускается только KotLetter Dev на тестовом эмуляторе KotLetter",
    )
    apk = a.shell("pm", "path", a.PKG).removeprefix("package:")
    a.check(re.fullmatch(r"/data/app/[\w./=~-]+/base.apk", apk), "нет тестовой сборки")
    a.check(
        a.shell("sha256sum", apk).split()[0] == hashlib.sha256((work / "fixture.apk").read_bytes()).hexdigest(),
        "установлена другая сборка",
    )
    forwards = [line.split()[-2:] for line in a.adb("reverse", "--list").decode().splitlines()]
    log = (work / "server.log").read_text().splitlines()
    for port, ready in [(1993, "READY"), (1465, "SMTP_READY")]:
        a.check(
            [f"tcp:{port}"] * 2 in forwards and f"{ready} {HOST}:{port}" in log,
            f"нет перенаправления на локальный тестовый сервер {port}",
        )
    context = ssl.create_default_context(cafile=str(work / "ca.pem"))
    folder_mail = threads and (work / "folder-mail-test").is_file()
    expected = {READER: (4, 3, 1) if threads else (3, 3, 0)}
    if not threads or both:
        expected[SECOND] = (1, 0, 0)
    for address, (incoming, archive, sent) in expected.items():
        counts = {"INBOX": incoming, "Archive": archive, "Sent": sent, "Trash": 0, "Drafts": 0}
        if folder_mail:
            counts["Junk"] = 0
        with imaplib.IMAP4_SSL(HOST, 1993, ssl_context=context, timeout=10) as client:
            client.login(address, a.VALID)
            for name, count in counts.items():
                a.check(
                    client.select(name, readonly=True) == ("OK", [str(count).encode()]),
                    f"неожиданное содержимое {address}/{name}",
                )
    a.step("Проверены тестовая сборка, локальный сервер и папки тестовой почты")
    return 6 if folder_mail else 5


def inbox(address):
    subject = {READER: a.FIRST, SECOND: "Второй профиль", THIRD: "Профиль third", FOURTH: "Профиль fourth"}[address]
    return a.wait(
        f"не получены входящие {address}",
        lambda p: a.has(p, "Обновить почту") and a.has(p, address) and a.has(p, subject),
    )


def add_profile(address, pause=True, folder_count=5):
    a.check(address in TEST_PROFILES, "допустимы только тестовые профили")
    fields = {EMAIL: address, a.HOST: HOST, a.PORT: "1993", "Сервер SMTP": HOST, "Порт SMTP": "1465"}
    with patch.dict(a.FIELDS, fields):
        ui = a.screen(EMAIL)
        for name in [EMAIL, a.HOST, a.PORT, a.PASSWORD, "Сервер SMTP", "Порт SMTP"]:
            ui = a.visible_control(ui, name)
            if name == a.PASSWORD or a.field(ui, name).get("text") != fields[name]:
                ui = a.enter(ui, name, fields.get(name, a.VALID))
        a.tap(ui, CHECK)
    confirm = "Проверить сервер"
    ui = a.screen(confirm)
    labels = {" ".join(n.get("text", "").split()) for n in ui.iter("node")}
    for port in (1993, 1465):
        a.check(f"{HOST} · {port} · TLS {address}" in labels, "неожиданный сервер или логин")
    a.tap(ui, confirm)
    ui = a.screen("Настройка папок")
    a.check(a.has(ui, f"Выбрано {folder_count} из {folder_count}"), "не все папки выбраны")
    a.tap(ui, "Сохранить и синхронизировать")
    ui = inbox(address)
    a.step(f"Загружена почта {address}")
    if not pause:
        return ui
    a.tap(ui, "Загрузка почты")
    a.tap(a.screen("Приостановить"), "Приостановить")
    a.tap(a.screen("Возобновить"), a.BACK)
    return a.screen("Папки")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("fixture", type=Path)
    parser.add_argument("--threads", action="store_true", help="подключить один ящик с цепочкой писем")
    parser.add_argument("--both", action="store_true", help="подключить и второй тестовый ящик для уведомлений")
    args = parser.parse_args()
    if args.both and not args.threads:
        parser.error("--both используется с --threads")
    folders = preflight(args.fixture, args.threads, args.both)
    ui = a.russian_sign_in()
    a.check_private_data(False)
    a.tap(ui, a.ADD_PROFILE)
    if args.threads:
        ui = add_profile(READER, pause=False, folder_count=folders)
        a.check(a.has(ui, "Финальный макет"), "нет последнего письма цепочки")
        if args.both:
            a.open_section(ui, "Почтовые профили")
            a.tap(a.screen("Добавить профиль"), "Добавить профиль")
            ui = add_profile(SECOND, pause=False, folder_count=folders)
            a.tap(ui, "Папки")
            select_inbox(READER)
            inbox(READER)
        a.check_private_data(True)
        a.step("Открыты входящие с цепочкой писем, синхронизация включена")
        return
    setup_profiles()


def select_inbox(address):
    a.check(a.PKG == "ru.kotletter.android.dev" and address in TEST_PROFILES, "только учебная почта")
    expand = f"Развернуть профиль {address}"
    collapse = f"Свернуть профиль {address}"
    ui = a.wait("нет профиля в меню", lambda p: a.has(p, expand) or a.has(p, collapse))
    if a.has(ui, expand):
        a.tap(ui, expand)
    folder = f"Открыть папку Входящие в профиле {address}"
    ui = a.screen(folder)
    a.check(a.has(ui, collapse), "раскрытие должно сохранить меню")
    a.tap(ui, folder)


def setup_profiles():
    ui = add_profile(READER)
    a.open_section(ui, "Почтовые профили")
    a.tap(a.screen("Добавить профиль"), "Добавить профиль")
    ui = add_profile(SECOND)
    a.tap(ui, "Папки")
    select_inbox(READER)
    ui = a.screen(READER)
    a.tap(ui, "Папки")
    a.tap(a.screen("Открыть папку Archive"), "Открыть папку Archive")
    ui = a.wait("не загрузился архив", lambda p: all(a.has(p, f"Архив {n}") for n in range(1, 4)))
    a.tap(ui, "Папки")
    a.tap(a.screen("Открыть папку Входящие"), "Открыть папку Входящие")
    a.wait("не открылись входящие", lambda p: a.has(p, READER) and a.has(p, a.FIRST))
    a.check_private_data(True)
    a.step("Открыты входящие первого ящика, проверены архив и второй профиль")


if __name__ == "__main__":
    main()
