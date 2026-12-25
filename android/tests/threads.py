"""Exercise conversations on a fresh, isolated KotLetter Dev fixture.

Prepare -compose -moves with the threads-test marker and sign in through
search_setup.py --threads. Start in the grouped reader@example.test Inbox.
Run python3 -B -u threads.py /path/to/fixture. With -idle, add --delivery to
check a live arrival at the end, or --delivery-only for just that check.
Both letters opened by this test are already read. No flags are changed.
"""

import argparse
import imaplib
import re
import ssl
import time
from pathlib import Path

import account as a
from mail_alerts import wait_for
from search_mail import SEARCH, enter_query, results
from search_setup import HOST, READER, preflight

ROOT = "Первый макет"
SENT = "Правки редактора"
SECOND = "Второй макет"
LAST = "Финальный макет"
COUNT = "Писем в цепочке 4"
OUTLINE = "Письма в цепочке"
GROUPING = "Группировать письма в цепочки"
NEW = "Новое письмо"


def check_flags(work, delivered=False):
    context = ssl.create_default_context(cafile=str(work / "ca.pem"))
    with imaplib.IMAP4_SSL(HOST, 1993, ssl_context=context, timeout=8) as client:
        client.login(READER, a.VALID)
        status, count = client.select("INBOX", readonly=True)
        a.check(status == "OK" and count == ([b"5"] if delivered else [b"4"]), "изменился состав входящих")
        unseen = b"1 2 5" if delivered else b"1 2"
        a.check(client.uid("SEARCH", None, "UNSEEN") == ("OK", [unseen]), "изменилась прочитанность")
        a.check(client.uid("SEARCH", None, "FLAGGED") == ("OK", [b"2"]), "изменилась отметка важности")


def inbox(grouped=True, delivered=False):
    def matches(ui):
        if not all(a.has(ui, label) for label in (READER, "Входящие", "Папки", "Обновить почту", a.FIRST, LAST)):
            return False
        if not a.unread(ui, 3 if delivered else 2) or a.has(ui, NEW) != delivered or a.has(ui, SENT):
            return False
        return a.has(ui, COUNT) == grouped and all(a.has(ui, title) != grouped for title in (ROOT, SECOND))

    return a.wait(f"неверное содержимое входящих, группировка {grouped}, новое письмо {delivered}", matches)


def conversation():
    a.tap(inbox(), COUNT)
    ui = a.screen(OUTLINE)
    a.check(all(a.has(ui, name) for name in (ROOT, SECOND, LAST, SENT)), "состав цепочки")
    a.tap(ui, a.BACK)
    a.tap(inbox(), LAST)
    a.tap(a.screen(OUTLINE), OUTLINE)
    ui = a.wait(
        "в цепочке нет всех четырёх писем или источника отправленного ответа",
        lambda p: all(a.has(p, text) for text in (ROOT, SENT, SECOND, LAST, "Отправленные", a.BACK)),
    )
    a.check(not a.has(ui, a.FIRST), "в цепочку попало постороннее письмо")
    a.tap(ui, SENT)
    ui = a.wait(
        "не открылась выбранная реплика из отправленных",
        lambda p: all(a.has(p, text) for text in (SENT, "Отправленные", "2 из 4", a.BACK))
        and any(n.get("text", "").strip() == "Пожалуйста, измените заголовок." for n in p.iter("node")),
    )
    a.tap(ui, a.BACK)
    ui = inbox()
    a.step("Цепочка включает ответ из отправленных. Возврат сохранил исходную папку")
    a.tap(ui, "Непрочитанные")
    ui = a.wait(
        "непрочитанные письма показаны с группировкой или неверным составом",
        lambda p: a.has(p, ROOT) and a.has(p, a.FIRST)
        and not any(a.has(p, label) for label in (LAST, SENT, SECOND, COUNT)),
    )
    a.tap(ui, "Все")
    inbox()
    a.step("Непрочитанные показаны отдельно, исходное письмо осталось непрочитанным")


def toggle(current):
    ui = a.open_section(inbox(grouped=current), "Основные")
    if not a.has(ui, GROUPING):
        a.shell("input", "swipe", 510, 1740, 510, 934, 440)
        ui = a.screen(GROUPING)
    a.tap(ui, GROUPING)
    a.close_section(a.screen(GROUPING))
    inbox(grouped=not current)


def search():
    a.tap(inbox(grouped=False), SEARCH)
    enter_query("design")
    ui = results("design", 4, LAST, SECOND, SENT, ROOT)
    a.tap(ui, "Папка")
    ui = results("design", 3, LAST, SECOND, ROOT)
    a.check(not a.has(ui, SENT), "в результаты папки попал ответ из отправленных")
    a.tap(ui, a.BACK)
    inbox(grouped=False)
    a.step("Поиск без группировки вернул четыре письма в профиле и три во входящих")


def grouped_search():
    a.tap(inbox(), SEARCH)
    enter_query("design")
    ui = results("design", 4, LAST, SECOND, SENT, ROOT)
    a.tap(ui, "Папка")
    ui = results("design", 1, COUNT, LAST)
    a.tap(ui, a.BACK)
    inbox()
    a.step("Группировка действует только в поиске по папке")


def idle_count(work):
    return (work / "server.log").read_text().splitlines().count("IDLE_READY true")


def delivery(work, previous=0):
    a.check(not any(work.glob("new-mail*")), "нужен новый стенд без прежних доставок")
    inbox()
    wait_for("нет готового IMAP IDLE", lambda: idle_count(work) > previous)
    started = time.monotonic()
    (work / "new-mail").touch(exist_ok=False)
    ui = inbox(delivered=True)

    def top(subject):
        bounds = a.label(ui, subject).get("bounds")
        return int(re.findall(r"-?\d+", bounds)[1])

    a.check(0 < top(NEW) < top(LAST) < top(a.FIRST), "новое письмо не стало первым в списке")
    elapsed = time.monotonic() - started
    check_flags(work, delivered=True)
    a.step(f"Новое письмо появилось сверху без ручного обновления. Проверка экрана заняла {elapsed:.1f} с")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("fixture", type=Path)
    options = parser.add_mutually_exclusive_group()
    options.add_argument("--delivery", action="store_true")
    options.add_argument("--delivery-only", action="store_true")
    args = parser.parse_args()
    work = args.fixture.resolve(strict=True)
    preflight(work, threads=True)
    check_flags(work)
    if args.delivery_only:
        delivery(work)
        return
    conversation()
    check_flags(work)
    toggle(True)
    previous = idle_count(work)
    a.restart()
    inbox(grouped=False)
    a.step("Отключение группировки сохранилось после перезапуска")
    search()
    toggle(False)
    grouped_search()
    check_flags(work)
    a.step("Группировка снова включена. На IMAP прочитанность и важность не изменились")
    if args.delivery:
        delivery(work, previous)


if __name__ == "__main__":
    main()
