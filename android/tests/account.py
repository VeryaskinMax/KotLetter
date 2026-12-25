"""Exercise the isolated dev APK against imap_fixture.go on the host's loopback.

Open the empty sign-in screen on KotLetter_API_37 and reverse TCP port 1993.
Run with the fixture directory and --reject-tls on an ordinary dev build first.
Run without that option on the separate test build trusting only the fixture CA.
Never pass real credentials to this script.
"""

import argparse
import imaplib
import io
import re
import ssl
import subprocess
import sys
import tarfile
import time
from pathlib import Path
from xml.etree import ElementTree as ET

from inbox import ADD, BACK, DEVICE, REMOVE, UNREAD, adb, check, has, label, shell, step, unread

PKG = "ru.kotletter.android.dev"
ACTIVITY = PKG + "/ru.kotletter.android.MainActivity"
ADD_PROFILE = "Добавить профиль"
CHECK = "Проверить подключение"
LOGIN, HOST, PORT, PASSWORD = "Адрес почты", "Сервер IMAP", "Порт IMAP", "Пароль IMAP"
FIELDS = {LOGIN: "reader@example.test", HOST: "127.0.0.1", PORT: "1993"}
VALID, INVALID = "Fixture123", "Rejected789"
TLS_ERROR = "Не удалось проверить сертификат сервера. Проверьте адрес IMAP и дату на устройстве."
AUTH_ERROR = "Сервер отклонил логин или пароль. Проверьте пароль приложения."
FIRST = "Привет с сервера"
SUBJECTS = [FIRST, "План поездки", "Встреча в пятницу"]
MARK_READ = "Отметить прочитанным"
SEEN, FLAGGED = b"\\Seen", b"\\Flagged"
MEETING_TEXT = "Встречаемся у входа в парк в шесть."
BODY = (
    "Письмо доставлено через IMAP. Кириллица работает. В пятницу мы едем на выставку и планируем "
    "встретиться у входа за полчаса до начала. Присоединяйтесь к нам, если будет время. "
    "После выставки можно зайти в небольшое кафе у реки. До встречи на набережной!"
)


def wait(reason, predicate):
    deadline = time.monotonic() + 25
    while time.monotonic() < deadline:
        raw = adb("exec-out", "uiautomator", "dump", "/dev/tty")
        start, end = raw.find(b"<hierarchy"), raw.find(b"</hierarchy>")
        if 0 <= start < end:
            xml = ET.fromstring(raw[start : end + len(b"</hierarchy>")])
            # A Compose dialog can have its own window.
            for root in xml.findall("node"):
                if root.get("package") == PKG and predicate(root):
                    return root
        time.sleep(0.25)
    raise AssertionError(reason)


def field(ui, name):
    # Compose can expose the label on a separate semantics node covering the
    # editable area. The visible caption above the field has different bounds.
    labels = {n.get("bounds") for n in ui.iter("node") if n.get("content-desc") == name}
    return next(
        (
            node
            for node in ui.iter("node")
            if node.get("class") == "android.widget.EditText" and node.get("bounds") in labels
        ),
        None,
    )


def target(ui, name):
    return field(ui, name) if name in FIELDS or name == PASSWORD else label(ui, name)


def screen(name):
    return wait(f"нет элемента экрана «{name}»", lambda ui: target(ui, name) is not None)


def tap(ui, name):
    node = target(ui, name)
    check(
        node is not None and node.get("package") == PKG and node.get("enabled") == "true",
        "недоступен элемент тестового APK",
    )
    l, t, r, b = map(int, re.findall(r"-?\d+", node.get("bounds")))
    check(0 <= l < r and 0 <= t < b, "элемент не виден")
    shell("input", "tap", (l + r) // 2, (t + b) // 2)


def russian_sign_in():
    """Select Russian through the app UI on a fresh Dev install only."""
    check(PKG == "ru.kotletter.android.dev", "разрешена только тестовая сборка")
    ui = wait("нет главного экрана", lambda p: has(p, "Перенос с компьютера") or has(p, "Transfer from computer"))
    if has(ui, "Transfer from computer"):
        check(has(ui, "Add profile"), "нет кнопки добавления профиля")
        tap(ui, "Русский")
        ui = screen("Перенос с компьютера")
    check(has(ui, "English") and has(ui, ADD_PROFILE), "язык входа не переключился")
    check(not any(n.get("class") == "android.widget.EditText" for n in ui.iter("node")), "на главной осталась форма")
    return ui


def open_section(ui, title):
    check(PKG == "ru.kotletter.android.dev", "разрешена только тестовая сборка")
    tap(ui, "Настройки аккаунта")
    menu = screen("Настройки")
    sections = ("Основные", "Почтовые профили", "Конфиденциальность", "Диагностика")
    check(all(has(menu, item) for item in sections), "не все разделы настроек доступны")
    positions = [int(re.findall(r"\d+", label(menu, item).get("bounds"))[1]) for item in sections]
    check(positions == sorted(set(positions)), "настройки должны идти сверху вниз")
    tap(menu, title)
    return wait("раздел не открылся", lambda p: has(p, title) and not has(p, "Настройки"))


def close_section(ui):
    tap(ui, BACK)
    tap(screen("Настройки"), BACK)


def enter(ui, name, text):
    if field(ui, name) is None:
        # A soft keyboard may cover the next input.
        check(any(n.get("focused") == "true" for n in ui.iter("node")), "форма недоступна")
        shell("input", "keyevent", "KEYCODE_BACK")
        ui = screen(name)
    tap(ui, name)
    ui = wait(
        f"поле «{name}» не получило фокус",
        lambda p: field(p, name) is not None and field(p, name).get("focused") == "true",
    )
    entry = field(ui, name)
    if name == PASSWORD:
        check(entry.get("password") == "true" and not entry.get("text"), "пароль не скрыт или не очищен")
    elif entry.get("text"):
        shell("input", "keyevent", "KEYCODE_MOVE_END", *(["KEYCODE_DEL"] * len(entry.get("text"))))
    shell("input", "text", text)
    if name == PASSWORD:
        return screen(name)
    return wait(
        f"поле «{name}» не приняло тестовое значение",
        lambda p: field(p, name) is not None and field(p, name).get("text") == text,
    )


def visible_control(ui, name):
    for _ in range(5):
        node = target(ui, name)
        if node is not None:
            _, top, _, bottom = map(int, re.findall(r"\d+", node.get("bounds")))
            if bottom - top > 35:
                return ui
        check(has(ui, CHECK), "нет формы профиля")
        shell("input", "swipe", 120, 1120, 120, 490, 470)
        ui = screen(CHECK)
    raise AssertionError(f"не видно элемент {name}")


def submit(ui, password):
    tap(ui, ADD_PROFILE)
    ui = screen(LOGIN)
    for name, value in FIELDS.items():
        ui = enter(visible_control(ui, name), name, value)
    # Only connect to the loopback fixture. SMTP has its own test in search_setup.
    check(all(field(ui, n) is not None and field(ui, n).get("text") == FIELDS[n] for n in (HOST, PORT)),
          "форма не соответствует локальному серверу")
    later = "Настроить отправку позже"
    tap(visible_control(ui, later), later)
    ui = enter(visible_control(screen(CHECK), PASSWORD), PASSWORD, password)
    tap(ui, CHECK)


def check_private_data(saved):
    # Restrict both the files and logcat to this exact debuggable package.
    uid = shell("run-as", PKG, "id", "-u")
    pid = shell("pidof", PKG)
    check(uid.isdigit() and pid.isdigit(), "не удалось определить процесс тестового APK")
    logs = adb("shell", "logcat", "-d", "--uid=" + uid, "--pid=" + pid)
    folders = set(shell("run-as", PKG, "ls", "-1").splitlines()) & {"files", "no_backup"}
    names = []
    data = b""
    if folders:
        data = adb("exec-out", "run-as", PKG, "tar", "-cf", "-", *sorted(folders))
        with tarfile.open(fileobj=io.BytesIO(data), mode="r:") as archive:
            names = [n.name for n in archive if n.isfile()]
            if saved:
                check("no_backup/account.bin" in names, "учётные данные отсутствуют")
                blob = archive.extractfile("no_backup/account.bin").read()
                check(blob and FIELDS[LOGIN].encode() not in blob, "нет защищённой записи аккаунта")
    for password in (VALID, INVALID):
        check(password.encode() not in logs, "открытый пароль в журнале процесса")
        check(password.encode() not in data, "открытый пароль в закрытых файлах")
    profiles = [n for n in names if n.startswith("files/accounts/")]
    if saved:
        check(
            any(re.fullmatch(r"files/accounts/([0-9a-f-]{36})/mail/\1\.sqlite", n) for n in profiles),
            "не найдена отдельная база аккаунта",
        )
    else:
        check(
            not profiles and not any(n.startswith("no_backup/account.bin") for n in names),
            "остались локальные файлы аккаунта",
        )


def inbox(updated=False):
    expected = (["Новое письмо"] if updated else []) + SUBJECTS
    return wait(
        "не совпали письма или счётчик непрочитанных",
        lambda p: (
            has(p, "Обновить почту")
            and unread(p, 3 if updated else 2)
            and [n.get("text") for n in p.iter("node") if n.get("text") in [*SUBJECTS, "Новое письмо"]]
            == expected
        ),
    )


def restart():
    shell("am", "force-stop", PKG)
    check("Status: ok" in shell("am", "start", "-W", "-n", ACTIVITY), "не удалось открыть приложение")


def server_flags(ca, *expected, updated=False):
    # Reconnect to observe only committed server changes. UID 3 is the test
    # subject. UIDs 1 and 2 must keep their original, distinct flags.
    wanted = {1: {SEEN}, 2: {FLAGGED}, 3: set(expected)}
    if updated:
        wanted[4] = set()
    context = ssl.create_default_context(cafile=str(ca))
    deadline = time.monotonic() + 20
    while time.monotonic() < deadline:
        with imaplib.IMAP4_SSL("127.0.0.1", 1993, ssl_context=context, timeout=10) as client:
            client.login(FIELDS[LOGIN], VALID)
            check(
                client.select("INBOX", readonly=True) == ("OK", [str(len(wanted)).encode()]),
                "неверное количество писем на тестовом сервере",
            )
            status, rows = client.uid("FETCH", "1:*", "(UID FLAGS)")
            check(status == "OK", "тестовый сервер не отдал отметки")
            actual = {}
            for row in rows:
                match = re.search(rb"\bUID (\d+)\b", row or b"")
                check(match and b"FLAGS (" in row, "неполный ответ с отметками IMAP")
                actual[int(match[1])] = set(imaplib.ParseFlags(row))
            if actual == wanted:
                return
        time.sleep(0.3)
    raise AssertionError("не совпали отметки на тестовом IMAP-сервере")


def check_attachment(ui, work):
    check(has(ui, "Сохранить файл check.txt"), "недоступно сохранение check.txt")
    # Only export the fixture, to a fresh filename, in the emulator's local
    # Downloads. Never accept a replacement prompt or a cloud destination.
    path = "/sdcard/Download/check.txt"
    check(shell("sh", "-c", "'test ! -e /sdcard/Download/check.txt && echo vacant'") == "vacant",
          "в загрузках уже есть check.txt")
    tap(ui, "Сохранить файл check.txt")
    for _ in range(8):
        raw = adb("exec-out", "uiautomator", "dump", "/dev/tty")
        start, end = raw.find(b"<hierarchy"), raw.find(b"</hierarchy>")
        if start < 0 or end < 0:
            continue
        xml = ET.fromstring(raw[start : end + len(b"</hierarchy>")])
        picker = next((n for n in xml.findall("node")
                       if n.get("package") in ("com.google.android.documentsui", "com.android.documentsui")), None)
        if picker is None or not has(picker, "check.txt"):
            continue
        check(any(has(picker, name) for name in ("Downloads", "Загрузки", "Download")),
              "для теста нужна локальная папка загрузок")
        save = next((n for n in picker.iter("node")
                     if n.get("resource-id") == "android:id/button1" and n.get("enabled") == "true"
                     and n.get("text", "").lower() in ("сохранить", "save")), None)
        if save is None:
            continue
        left, top, right, bottom = map(int, re.findall(r"\d+", save.get("bounds")))
        shell("input", "tap", (left + right) // 2, (top + bottom) // 2)
        break
    else:
        raise AssertionError("не найдено системное окно сохранения файла")
    screen("Файл сохранён")
    check(adb("exec-out", "cat", path) == b"KotLetter attachment check\n", "содержимое вложения не совпало")
    # This file was absent immediately before saving, and its bytes match the fixture.
    shell("rm", path)
    step("Вложение сохранено через системное окно, все байты совпали")


def html_message(ui, work):
    tap(ui, SUBJECTS[2])

    def html_visible(root):
        return (
            has(root, "HTML") and has(root, "Текст") and has(root, "Вложения: 1")
            and has(root, "Внешние изображения скрыты")
            and any(node.get("class") == "android.webkit.WebView"
                    and has(node, "Встреча в парке") and has(node, "Карта парка")
                    and has(node, "Синий прямоугольник") for node in root.iter("node"))
        )

    ui = wait("не открылась HTML-версия письма с файлом и встроенной картинкой", html_visible)
    tap(ui, "Карта парка")
    ui = screen("Открыть ссылку вне KotLetter?")
    check(has(ui, "example.invalid"), "адрес ссылки не показан")
    tap(ui, "Отмена")
    ui = wait("не удалось закрыть подтверждение ссылки", html_visible)
    tap(ui, "Текст")
    ui = wait(
        "не открылась текстовая альтернатива",
        lambda p: has(p, "HTML") and has(p, MEETING_TEXT) and not html_visible(p),
    )
    tap(ui, "HTML")
    ui = wait("не удалось вернуться к HTML", html_visible)
    tap(ui, "Просмотреть check.txt")
    ui = wait("не открыт текст из шапки письма", lambda p: any(
        n.get("text", "").strip() == "KotLetter attachment check" for n in p.iter("node")))
    tap(ui, "Закрыть")
    ui = wait("не вернулись к HTML из предпросмотра", html_visible)
    tap(ui, "Вложения: 1")
    ui = screen("Сохранить файл check.txt")
    tap(ui, "Просмотреть check.txt")
    ui = wait("не открыт текст из списка вложений", lambda p: any(
        n.get("text", "").strip() == "KotLetter attachment check" for n in p.iter("node")))
    tap(ui, "Закрыть")
    ui = screen("Сохранить файл check.txt")
    tap(ui, "Просмотреть blue.png")
    ui = wait(
        "не открылась картинка",
        lambda p: any(n.get("content-desc") == "blue.png" for n in p.iter("node")),
    )
    tap(ui, "Закрыть")
    ui = screen("Сохранить файл check.txt")
    check_attachment(ui, work)
    tap(screen("Сохранить файл check.txt"), "Закрыть")
    tap(screen(BACK), BACK)
    step("Проверены HTML, текстовая альтернатива, список файлов и просмотр текста и картинки")


def test(work, reject_tls):
    ca, marker = work / "ca.pem", work / "new-mail"
    check(ca.is_file() and not marker.exists(), "нужен новый каталог работающей фикстуры с ca.pem")
    check(re.fullmatch(r"emulator-\d+", DEVICE), "нужен эмулятор Android")
    check(shell("getprop", "ro.boot.qemu.avd_name") == "KotLetter_API_37", "неверный эмулятор")
    ui = russian_sign_in()
    check_private_data(False)
    step("У тестового приложения нет сохранённого аккаунта")
    submit(ui, INVALID)
    ui = screen(TLS_ERROR if reject_tls else AUTH_ERROR)
    check_private_data(False)
    if reject_tls:
        step("Недоверенный сертификат отклонён, профиль не сохранён")
        return
    step("Неверный пароль отклонён, профиль не сохранён")
    # An interrupted connection check must not create a profile or save a key.
    pause = work / "pause-login"
    pause.touch(exist_ok=False)
    try:
        tap(ui, BACK)
        submit(russian_sign_in(), VALID)
        screen("Проверяем подключение…")
        check_private_data(False)
        restart()
    finally:
        pause.unlink(missing_ok=True)
    ui = russian_sign_in()
    check_private_data(False)
    step("При прерывании проверки профиль не записан")
    submit(ui, VALID)
    ui = screen("Подключение проверено")
    check(has(ui, "Настройка папок") and has(ui, "Входящие"), "нет настройки папок")
    check_private_data(False)
    step("Список получен до сохранения профиля")
    tap(ui, "Сохранить и синхронизировать")
    ui = inbox()
    check_private_data(True)
    step("Загружены три письма IMAP, пароль не обнаружен в открытом виде")
    server_flags(ca)
    tap(ui, "Загрузка почты")
    tap(screen("Приостановить"), "Приостановить")
    tap(screen("Возобновить"), BACK)
    tap(screen(FIRST), FIRST)
    ui = wait(
        "не удалось прочитать полный текст",
        lambda p: (
            has(p, "Назад")
            and has(p, "sender3@example.test")
            and has(p, UNREAD)
            and any(" ".join(n.get("text", "").split()) == BODY for n in p.iter("node"))
        ),
    )
    check(has(ui, "Отметки сохранятся на сервере после возобновления синхронизации."),
          "нет пояснения об отложенной отправке отметок")
    server_flags(ca)
    restart()
    ui = wait("не сохранилась локальная отметка", lambda p: has(p, FIRST) and unread(p, 1))
    server_flags(ca)
    tap(ui, "Загрузка почты")
    tap(screen("Возобновить"), "Возобновить")
    server_flags(ca, SEEN)
    tap(screen("Приостановить"), BACK)
    tap(screen(FIRST), FIRST)
    ui = screen(UNREAD)
    step("Прочтение сохранено на паузе и подтверждено по IMAP после перезапуска и возобновления")
    tap(ui, ADD)
    ui = screen(REMOVE)
    server_flags(ca, SEEN, FLAGGED)
    tap(ui, REMOVE)
    ui = screen(ADD)
    server_flags(ca, SEEN)
    step("Отметка важности установлена и снята на сервере")
    tap(ui, UNREAD)
    ui = screen(MARK_READ)
    server_flags(ca)
    tap(ui, BACK)
    inbox()
    step("Письмо снова непрочитанное на устройстве и на сервере")
    restart()
    ui = inbox()
    check_private_data(True)
    server_flags(ca)
    step("Профиль, письма и отметки восстановлены после перезапуска")
    html_message(ui, work)
    ui = inbox()
    server_flags(ca)
    marker.touch(exist_ok=False)
    try:
        tap(ui, "Обновить почту")
        ui = inbox(updated=True)
        check_private_data(True)
        step("Обновление с сохранённым паролем загрузило четвёртое письмо")
        open_section(ui, "Почтовые профили")
        ui = screen("Выйти из аккаунта")
        tap(ui, "Выйти из аккаунта")
        ui = screen("Выйти")
        check(has(ui, "Отмена"), "нет подтверждения выхода")
        tap(ui, "Выйти")
        russian_sign_in()
        check_private_data(False)
        server_flags(ca, updated=True)
        step("Локальные данные удалены после подтверждения выхода, на сервере четыре письма")
    finally:
        marker.unlink(missing_ok=True)


if __name__ == "__main__":
    args = argparse.ArgumentParser(description=__doc__)
    args.add_argument("work", type=Path, help="каталог временного CA")
    args.add_argument("--reject-tls", action="store_true", help="проверить только отказ недоверенному CA")
    options = args.parse_args()
    try:
        reader = options.work / "reader-test"
        reader.touch(exist_ok=False)
        try:
            test(options.work, options.reject_tls)
        finally:
            reader.unlink(missing_ok=True)
    except AssertionError as exc:
        sys.exit(str(exc))
    except (OSError, subprocess.SubprocessError, ET.ParseError, tarfile.TarError, imaplib.IMAP4.error) as exc:
        # adb exceptions can contain the full input command or process output.
        sys.exit(f"Сбой проверки тестового приложения ({type(exc).__name__})")
