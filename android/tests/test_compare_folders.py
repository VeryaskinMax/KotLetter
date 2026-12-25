"""Tests for compare_inbox.py. Uses only temporary synthetic databases."""

import hashlib
import json
from pathlib import Path
import sqlite3
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

if __package__:
    from . import compare_inbox
else:
    import compare_inbox


def digest(data):
    return hashlib.sha256(data).hexdigest()[:16]


class CompareFoldersTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.path = Path(temp.name) / "Тест #1.sqlite"
        self.db = sqlite3.connect(self.path)
        self.addCleanup(self.db.close)
        self.db.executescript("""
            CREATE TABLE folders(remote TEXT PRIMARY KEY, local TEXT, valid INTEGER,
                                 selected INTEGER, selectable INTEGER, present INTEGER);
            CREATE TABLE inventory(remote TEXT PRIMARY KEY, history INTEGER, incoming INTEGER);
            CREATE TABLE skipped_fetch(remote TEXT, valid INTEGER, uid INTEGER);
            CREATE TABLE messages(id INTEGER PRIMARY KEY, remote TEXT, valid INTEGER, uid INTEGER,
                                  subject TEXT, content TEXT, seen INTEGER, local_override TEXT);
            CREATE TABLE importance(message INTEGER PRIMARY KEY, marked INTEGER);
            INSERT INTO folders VALUES
                ('INBOX', 'Входящие', 777, 1, 1, 1),
                ('INBOX.Заказы.Чеки', 'Входящие/Чеки', 777, 1, 1, 1),
                ('Archive', 'Архив', 25, 1, 1, 1),
                ('Inactive', 'Без синхронизации', 1, 0, 1, 1),
                ('Container', 'Группа', 1, 1, 0, 1),
                ('Deleted', 'Удалена', 1, 1, 1, 0);
            INSERT INTO inventory VALUES
                ('INBOX', 0, 1), ('INBOX.Заказы.Чеки', 2, 1),
                ('Archive', 0, 0), ('Deleted', 22, 2);
            INSERT INTO messages VALUES
                (1, 'INBOX', 777, 9, 'Привет:123', '{"Body":"Яблоко 🎀"}', 1, NULL),
                (2, 'INBOX.Заказы.Чеки', 777, 9, 'private', '{"Body":"secret"}', 0, 'Входящие'),
                (3, 'INBOX.Заказы.Чеки', 777, 31, CAST(x'ff23' AS TEXT), '{"NeedsDownload":true}', 1, NULL),
                (4, 'INBOX.Заказы.Чеки', 776, 9, 'stale', '{"NeedsDownload":true}', 0, NULL),
                (5, 'Deleted', 1, 9, 'gone', '{}', 0, NULL);
            INSERT INTO importance VALUES (2, 1);
            INSERT INTO skipped_fetch VALUES
                ('INBOX.Заказы.Чеки', 777, 3), ('INBOX.Заказы.Чеки', 776, 4),
                ('INBOX', 776, 5), ('Inactive', 1, 6);
        """)

    def test_messages_are_scoped_to_remote_and_validity(self):
        inbox, archive, nested = compare_inbox.compare_all(self.path)
        self.assertEqual(inbox["remote"], "INBOX")
        self.assertEqual(inbox["idDigest"], digest(b"9\n"))
        # The same UTF-8 reference as TestContentDigestUsesUTF8Lengths in Go.
        self.assertEqual(inbox["contentDigest"], "0aca2b91bad452e5")
        self.assertEqual(archive["remote"], "Archive")
        self.assertEqual(archive["server"], 0)
        self.assertEqual(archive["contentDigest"], digest(b""))
        self.assertEqual(nested, {
            "remote": "INBOX.Заказы.Чеки", "local": "Входящие/Чеки", "validity": 777,
            "loaded": 2, "server": 3, "skipped": 1, "headersOnly": 1, "unread": 1,
            "idDigest": digest(b"31\n9\n"),
            "flagDigest": digest(b"31,1,0\n9,0,1\n"),
            "contentDigest": digest(b"31:2:\xff#0:9:7:private6:secret"),
        })

    def test_unknown_inventory_is_not_empty(self):
        self.db.execute("DELETE FROM inventory WHERE remote='Archive'")
        self.db.commit()
        result = compare_inbox.report(self.path)
        self.assertEqual(result["folders"][1]["server"], -1)
        self.assertEqual(result["server"], -1)
        self.assertEqual(result["loaded"], 3)

    def cli(self, *args):
        return subprocess.check_output(
            [sys.executable, "-B", compare_inbox.__file__, *args, self.path], text=True
        )

    def test_default_cli_and_all_folders_do_not_write_or_print_mail(self):
        before = compare_inbox.stamp(self.path), self.path.read_bytes()
        legacy = self.cli()
        self.assertEqual(legacy.splitlines(), [
            "Сохранено 1", "Только заголовки 0", "UIDVALIDITY 777",
            "Письма " + digest(b"9\n"), "Отметки " + digest(b"9,1,0\n"),
            "Темы и текст 0aca2b91bad452e5",
        ])
        raw = self.cli("--all")
        for word in ("private", "secret", "Привет", "Яблоко", "Deleted"):
            self.assertNotIn(word, raw)
        result = json.loads(raw)
        self.assertEqual(len(result.pop("folders")), 3)
        self.assertEqual(result, {"loaded": 3, "server": 4, "skipped": 1, "headersOnly": 1, "unread": 1})
        self.assertEqual(before, (compare_inbox.stamp(self.path), self.path.read_bytes()))
        self.assertEqual(list(self.path.parent.iterdir()), [self.path])

    def test_rejects_pending_wal(self):
        self.db.execute("PRAGMA journal_mode = WAL")
        self.db.execute("UPDATE messages SET seen=1")
        self.db.commit()
        with self.assertRaisesRegex(RuntimeError, "занята"):
            compare_inbox.compare_all(self.path)

    def test_rejects_a_database_changed_during_the_scan(self):
        scan = compare_inbox._messages

        def change_after_read(*args):
            values = scan(*args)
            self.db.execute("UPDATE messages SET seen=1 WHERE id=2")
            self.db.commit()
            return values

        with patch.object(compare_inbox, "_messages", change_after_read):
            with self.assertRaisesRegex(RuntimeError, "изменилась"):
                compare_inbox.compare_all(self.path)


if __name__ == "__main__":
    unittest.main()
