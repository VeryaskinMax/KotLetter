"""ANDROID_SERIAL=emulator-... python3 -B tests/hidden_folder.py /path/to/fixture

Only the temporary Dev APK and one synthetic reader account. Start on Archive.
The host fixture must use -moves -compose -idle and loopback port 1993.
"""
import hashlib
import imaplib
import io
import os
from pathlib import Path
import re
import sqlite3
import ssl
import sys
import tarfile
import tempfile
import time

import account as a


def starred():
    # A stock Android image may not have sqlite3. Read a disposable copy,
    # including WAL, without keeping the app in the foreground via UI automation.
    raw = a.adb("exec-out", "run-as", a.PKG, "tar", "-cf", "-", "files/accounts")
    with tempfile.TemporaryDirectory() as tmp, tarfile.open(fileobj=io.BytesIO(raw)) as archive:
        db = Path(tmp) / "test.sqlite"
        paths = [n for n in archive.getnames() if re.fullmatch(
            r"files/accounts/([0-9a-f-]{36})/mail/\1\.sqlite", n)]
        a.check(len(paths) == 1, "ожидается один временный профиль")
        for suffix in ("", "-wal"):
            if paths[0] + suffix in archive.getnames():
                Path(str(db) + suffix).write_bytes(archive.extractfile(paths[0] + suffix).read())
        con = sqlite3.connect(db.as_uri() + "?mode=ro", uri=True)
        try:
            row = con.execute("""SELECT coalesce(i.marked,0) FROM messages m
                LEFT JOIN importance i ON i.message=m.id
                WHERE m.remote='Archive' AND m.uid=41 AND m.subject='Архив 1'""").fetchone()
            a.check(row is not None, "нет тестового письма на устройстве")
            return bool(row[0])
        finally:
            con.close()


def wait_for(value, start):
    while time.monotonic() - start < 16:
        if starred() == value:
            a.step(f"звёздочка={value}, IMAP → SQLite за {time.monotonic() - start:.2f} с")
            return
        time.sleep(.25)
    raise AssertionError("изменение не появилось за 16 секунд")


def run(work):
    a.check(re.fullmatch(r"emulator-\d+", os.environ.get("ANDROID_SERIAL", "")), "нужен тестовый эмулятор")
    apk = a.shell("pm", "path", a.PKG).removeprefix("package:")
    a.check(re.fullmatch(r"/data/app/[\w./=~-]+/base.apk", apk), "не найден Dev APK")
    a.check(a.shell("sha256sum", apk).split()[0] == hashlib.sha256((work / "fixture.apk").read_bytes()).hexdigest(),
            "нужен APK именно этого временного сервера")
    a.screen("Архив 1")
    a.check(not starred(), "письмо уже отмечено")
    tls = ssl.create_default_context(cafile=str(work / "ca.pem"))
    with imaplib.IMAP4_SSL("127.0.0.1", 1993, ssl_context=tls, timeout=8) as peer:
        peer.login("reader@example.test", a.VALID)
        a.check(peer.select("Archive") == ("OK", [b"3"]), "неверный состав Archive")
        meta, body = next(p for p in peer.uid("FETCH", "41", "(FLAGS BODY.PEEK[TEXT])")[1] if isinstance(p, tuple))
        a.check(b"Archive message 1" in body and a.FLAGGED not in meta, "неверная тестовая почта")
        a.shell("input", "keyevent", "HOME")
        try:
            time.sleep(1)
            top = [s for s in a.shell("dumpsys", "activity", "activities").splitlines()
                   if "topResumedActivity=" in s or "mResumedActivity:" in s]
            a.check(top and all(a.PKG not in s for s in top), "Dev APK остался на переднем плане")
            try:
                a.check(peer.uid("STORE", "41", "+FLAGS.SILENT", r"(\Flagged)")[0] == "OK", "STORE")
                wait_for(True, time.monotonic())
            finally:
                a.check(peer.uid("STORE", "41", "-FLAGS.SILENT", r"(\Flagged)")[0] == "OK", "возврат отметки")
            wait_for(False, time.monotonic())
        finally:
            a.shell("am", "start", "-W", "-f", "0x10200000", "-a", "android.intent.action.MAIN",
                    "-c", "android.intent.category.LAUNCHER", "-n", a.ACTIVITY)


if __name__ == "__main__":
    run(Path(sys.argv[1]))
