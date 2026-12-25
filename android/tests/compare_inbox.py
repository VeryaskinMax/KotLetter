"""Сверка локальной базы KotLetter для Mac с папками Android."""

import argparse
from contextlib import contextmanager
import hashlib
import json
from pathlib import Path
import sqlite3


def stamp(path):
    def version(file):
        try:
            info = file.stat()
            return info.st_ino, info.st_size, info.st_mtime_ns
        except FileNotFoundError:
            return None

    return tuple(version(Path(str(path) + suffix)) for suffix in ("", "-wal", "-journal"))


@contextmanager
def _snapshot(path):
    path = Path(path).resolve(strict=True)
    before = stamp(path)
    # immutable prevents even lock or shared-memory writes. Never ignore an
    # outstanding WAL or trust the result if a writer changed this snapshot.
    if any(side and side[1] for side in before[1:]):
        raise RuntimeError("База занята. Повторите сверку после записи изменений.")
    db = sqlite3.connect(path.as_uri() + "?mode=ro&immutable=1", uri=True)
    try:
        db.execute("PRAGMA query_only = ON")
        db.execute("PRAGMA temp_store = MEMORY")
        db.execute("BEGIN")
        yield db
    finally:
        db.close()
    if stamp(path) != before:
        raise RuntimeError("Во время сверки база изменилась. Повторите проверку.")


def _messages(db, remote, validity):
    # UID is scoped to one IMAP folder and its current UIDVALIDITY. A local
    # alias or a routing override must never change the IMAP comparison.
    # Read bytes directly. Old subjects may contain non-UTF-8 octets.
    rows = db.execute("""
        SELECT m.uid, m.seen, coalesce(i.marked, 0), CAST(m.subject AS blob),
               CAST(coalesce(json_extract(m.content, '$.Body'), '') AS blob),
               coalesce(json_extract(m.content, '$.NeedsDownload'), 0)
        FROM messages m LEFT JOIN importance i ON i.message=m.id
        WHERE m.remote=? AND m.valid=? ORDER BY m.uid DESC
    """, (remote, validity))
    ids, flags, content = (hashlib.sha256() for _ in range(3))
    count = partial = unread = 0
    for uid, seen, marked, subject, body, header_only in rows:
        count += 1
        partial += int(header_only == 1)
        unread += int(seen == 0)
        ids.update(f"{uid}\n".encode())
        flags.update(f"{uid},{seen},{marked}\n".encode())
        content.update(f"{uid}:{len(subject)}:".encode())
        content.update(subject)
        content.update(f"{len(body)}:".encode())
        content.update(body)
    return {
        "loaded": count,
        "headersOnly": partial,
        "unread": unread,
        "validity": validity,
        "idDigest": ids.hexdigest()[:16],
        "flagDigest": flags.hexdigest()[:16],
        "contentDigest": content.hexdigest()[:16],
    }


def compare(path):
    with _snapshot(path) as db:
        folder = db.execute(
            "SELECT remote, valid FROM folders WHERE upper(remote)='INBOX' AND present"
        ).fetchone()
        if folder is None:
            raise RuntimeError("В базе нет папки «Входящие».")
        inbox = _messages(db, *folder)
    return {
        "Сохранено": inbox["loaded"],
        "Только заголовки": inbox["headersOnly"],
        "UIDVALIDITY": inbox["validity"],
        "Письма": inbox["idDigest"],
        "Отметки": inbox["flagDigest"],
        "Темы и текст": inbox["contentDigest"],
    }


def compare_all(path):
    """Return one summary for each selected, present IMAP mailbox."""
    with _snapshot(path) as db:
        folders = db.execute("""
            SELECT f.remote, f.local, f.valid, coalesce(i.history + i.incoming, -1),
                   (SELECT count(*) FROM skipped_fetch k
                    WHERE k.remote = f.remote AND k.valid = f.valid)
            FROM folders f LEFT JOIN inventory i USING(remote)
            WHERE f.selected AND f.selectable AND f.present
            ORDER BY lower(f.remote) != 'inbox', f.remote
        """)
        return [
            dict(remote=remote, local=local, server=server, skipped=skipped,
                 **_messages(db, remote, validity))
            for remote, local, validity, server, skipped in folders
        ]


def report(path):
    folders = compare_all(path)
    totals = {
        key: sum(folder[key] for folder in folders)
        for key in ("loaded", "server", "skipped", "headersOnly", "unread")
    }
    if any(folder["server"] < 0 for folder in folders):
        totals["server"] = -1
    return dict(folders=folders, **totals)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("database", type=Path, help="Путь к базе SQLite одного профиля KotLetter")
    parser.add_argument("--all", action="store_true", help="Вывести все выбранные папки и итоги в JSON")
    args = parser.parse_args()
    try:
        if args.all:
            print(json.dumps(report(args.database), ensure_ascii=False))
        else:
            for label, value in compare(args.database).items():
                print(label, value)
    except RuntimeError as error:
        raise SystemExit(str(error))
    except (sqlite3.Error, OSError):
        raise SystemExit("Не удалось прочитать базу KotLetter. Проверьте файл и повторите сверку.")
