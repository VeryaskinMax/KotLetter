"""Check new-mail alerts on the isolated KotLetter_API_37 debug app.

Start a fresh imap_fixture.go -idle -moves -compose on 127.0.0.1:1993 with
ca.pem and server.log in the directory passed as the only argument. Sign in as
reader@example.test, enable new-mail alerts and allow notifications. Leave the
unfiltered Inbox on screen with the original three messages and sync enabled.
Only the synthetic UID 4 is marked read. The new-mail trigger stays in place.
"""

import imaplib
import re
import ssl
import sys
import time
from xml.etree import ElementTree as ET
from pathlib import Path

import account as a
from inbox import row

PROFILE = "reader@example.test"
SUBJECT = "Новое письмо"
PREVIEW = "Это письмо появилось при повторной загрузке."
REFRESH = "Обновить почту"
GROUP = r"inbox_arrivals/[0-9a-f-]{36}"


def wait_for(reason, check):
    deadline = time.monotonic() + 30
    while not check():
        a.check(time.monotonic() < deadline, reason)
        time.sleep(0.3)


def inbox(seen=None):
    def matches(ui):
        if not all(a.has(ui, key) for key in [PROFILE, "Входящие", "Папки", REFRESH, *a.SUBJECTS]):
            return False
        if seen is None:
            return a.unread(ui, 2) and not a.has(ui, SUBJECT)
        letter = row(ui, SUBJECT)
        return (
            letter is not None and letter.get("long-clickable") == "true"
            and a.has(letter, "Test") and a.has(letter, PREVIEW)
            and a.has(letter, "Непрочитанное") == (not seen)
            and a.unread(ui, 2 if seen else 3)
        )

    return a.wait("неверный профиль, папка, отметки или набор тестовых писем", matches)


def alerts(posted):
    # Only active keys count. The historical section of dumpsys retains
    # canceled notification records. Never print the device's notification data.
    keys = a.shell("cmd", "notification", "list").splitlines()
    active = []
    for line in keys:
        parts = line.strip().split("|")
        if len(parts) >= 5 and parts[1] == a.PKG and parts[3].startswith("inbox_arrivals/"):
            active.append((parts[2], parts[3]))
    if not posted:
        return not active
    letters = [tag for ident, tag in active if ident == "7403" and re.fullmatch(GROUP + r"/1/4/-?\d+", tag)]
    if len(letters) != 1 or len(active) != 2:
        return False
    group = letters[0].rsplit("/", 3)[0]
    if ("7404", group) not in active:
        return False
    dump = a.shell("dumpsys", "notification", "--package", a.PKG)
    return any("pkg=" + a.PKG in line and "tag=" + letters[0] in line for line in dump.splitlines())


def confirmed_read(ca):
    with imaplib.IMAP4_SSL("127.0.0.1", 1993, ssl_context=ssl.create_default_context(cafile=str(ca)), timeout=8) as imap:
        imap.login(PROFILE, a.VALID)
        a.check(imap.select("INBOX", readonly=True) == ("OK", [b"4"]), "изменился состав тестовых писем")
        return imap.uid("SEARCH", None, "UNSEEN") == ("OK", [b"2 3"]) and (
            imap.uid("SEARCH", None, "FLAGGED") == ("OK", [b"2"])
        )


def tap_alert(subject):
    # Only interact with the expected test notification on the disposable AVD.
    a.check(a.shell("getprop", "ro.boot.qemu.avd_name") == "KotLetter_API_37", "неверный эмулятор")
    a.shell("cmd", "statusbar", "expand-notifications")
    try:
        time.sleep(1)
        raw = a.adb("exec-out", "uiautomator", "dump", "/dev/tty")
        root = ET.fromstring(raw[raw.index(b"<hierarchy"):raw.index(b"</hierarchy>") + len(b"</hierarchy>")])
        nodes = [node for node in root.iter("node") if node.get("package") == "com.android.systemui"
                 and node.get("resource-id") == "android:id/text" and subject in node.get("text", "")]
        a.check(len(nodes) == 1, "нужно одно уведомление о тестовом письме")
        l, t, r, b = map(int, re.findall(r"-?\d+", nodes[0].get("bounds")))
        a.check(0 <= l < r and 0 < t < b, "уведомление не видно")
        a.shell("input", "tap", (l + r) // 2, (t + b) // 2)
        ui = a.screen("Отметить непрочитанным")
        body = any(n.get("text", "").strip() == PREVIEW for n in ui.iter("node"))
        a.check(a.has(ui, subject) and body, "открыто другое письмо")
    finally:
        a.shell("cmd", "statusbar", "collapse")
    _, _, width, height = map(int, re.findall(r"-?\d+", ui.get("bounds")))
    a.shell("input", "swipe", width - 2, height // 2, width // 2, height // 2, 380)
    a.screen("Папки")


def test(work):
    ca, log = work / "ca.pem", work / "server.log"
    a.check(ca.is_file() and log.is_file() and not any(work.glob("new-mail*")), "нужен свежий тестовый сервер")
    a.check("READY 127.0.0.1:1993" in log.read_text().splitlines(), "нужен локальный IMAP")
    a.check(re.fullmatch(r"emulator-\d+", a.DEVICE), "нужен эмулятор")
    a.check(a.shell("getprop", "ro.boot.qemu.avd_name") == "KotLetter_API_37", "неверный эмулятор")
    a.check(a.PKG == "ru.kotletter.android.dev", "нужна тестовая сборка")
    a.check("android.permission.POST_NOTIFICATIONS: granted=true" in a.shell("dumpsys", "package", a.PKG),
            "выдайте разрешение на уведомления тестовой сборке")
    inbox()
    a.server_flags(ca)
    wait_for("не началось ожидание IDLE", lambda: "IDLE_READY true" in log.read_text().splitlines())
    a.check(alerts(False), "уведомление о старой почте")
    a.step("После первоначальной загрузки нет уведомлений о старых письмах")

    (work / "new-mail").touch(exist_ok=False)
    wait_for("нет одного уведомления UID 4 и сводки", lambda: alerts(True))
    a.server_flags(ca, updated=True)
    ui = inbox(seen=False)
    a.step("Новое письмо и уведомление появились без ручного обновления")

    tap_alert(SUBJECT)
    inbox(seen=True)
    wait_for("прочтение из уведомления не подтверждено", lambda: confirmed_read(ca))
    wait_for("уведомление осталось после открытия", lambda: alerts(False))
    a.step("Нажатие открыло нужное письмо, жест вернул во входящие")

    hold = work / "pause-login"
    hold.touch(exist_ok=False)
    try:
        a.tap(inbox(seen=True), REFRESH)
        ui = a.screen("Идёт загрузка")
        swipe_read(ui)
        ui = a.wait("отметка ждёт завершения IMAP", lambda u: a.has(u, "Идёт загрузка") and
                    row(u, SUBJECT) is not None and a.has(row(u, SUBJECT), "Непрочитанное"))
        a.check(f"|{a.PKG}|7402|" not in a.shell("cmd", "notification", "list"),
                "повторная проверка показала системное уведомление")
    finally:
        hold.unlink()
    inbox(seen=False)
    wait_for("сервер не подтвердил непрочитанное письмо", lambda: confirmed_unread(ca))
    a.step("Свайп сразу изменил отметку при остановленном входе IMAP")
    swipe_read(inbox(seen=False))
    inbox(seen=True)
    wait_for("сервер не подтвердил прочтение UID 4", lambda: confirmed_read(ca))
    wait_for("уведомление или сводка остались после прочтения", lambda: alerts(False))
    a.step("Свайп отметил только новое письмо прочитанным")

    count = log.read_text().splitlines().count("IDLE_READY true")
    a.tap(inbox(seen=True), REFRESH)
    wait_for("после обновления нет нового IDLE", lambda: log.read_text().splitlines().count("IDLE_READY true") > count)
    inbox(seen=True)
    a.check(alerts(False), "повторное уведомление после обновления")
    a.step("После обновления уведомления не появились повторно")


def confirmed_unread(ca):
    with imaplib.IMAP4_SSL("127.0.0.1", 1993, ssl_context=ssl.create_default_context(cafile=str(ca)), timeout=8) as imap:
        imap.login(PROFILE, a.VALID)
        imap.select("INBOX", readonly=True)
        return imap.uid("SEARCH", None, "UNSEEN") == ("OK", [b"2 3 4"])


def swipe_read(ui):
    letter = row(ui, SUBJECT)
    left, top, right, bottom = map(int, re.findall(r"-?\d+", letter.get("bounds")))
    _, t, _, b = map(int, re.findall(r"-?\d+", a.label(letter, SUBJECT).get("bounds")))
    a.check(0 <= left < right and 0 < top <= t < b <= bottom, "строка письма не видна")
    margin, y = (right - left) // 5, (t + b) // 2
    a.shell("input", "swipe", left + margin, y, right - margin, y, 360)


if __name__ == "__main__":
    test(Path(sys.argv[1]))
