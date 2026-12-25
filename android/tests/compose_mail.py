"""Smoke test of a .dev build already connected to imap_fixture.go -compose.

Run from the mailbox list after configuring both TLS ports with the fake profile.
The message never leaves the local SMTP sink. No real accounts or file picker.
"""

import sys
import time
from email import policy
from email.parser import BytesParser
from pathlib import Path

import account as a


def tap(name):
    a.tap(a.screen(name), name)


def test(work):
    address = a.FIELDS[a.LOGIN]
    log = (work / "server.log").read_text()
    a.check("SMTP_READY 127.0.0.1:1465" in log and "READY 127.0.0.1:1993" in log, "нет сервера")
    a.open_section(a.screen("Настройки аккаунта"), "Почтовые профили")
    profile = a.screen("SMTP · 127.0.0.1 · 1465 · TLS")
    a.check(not a.has(profile, "Настроить отправку"), "дублирующая кнопка настройки SMTP")
    for label in [address, "IMAP · 127.0.0.1 · 1993 · TLS", "SMTP · 127.0.0.1 · 1465 · TLS"]:
        a.check(a.has(profile, label), "требуется локальный профиль")
    a.close_section(profile)
    tap("Написать")
    ui = a.screen("Новое письмо")
    subject = f"KotLetter-{time.time_ns()}"
    body = "DraftRestore"
    values = {"Кому": address, "Тема": subject, "Текст письма": body}
    # Field labels in the editor can be siblings of the edit node.
    old = a.FIELDS.copy()
    try:
        a.FIELDS.update(values)
        for name, value in values.items():
            ui = a.enter(ui, name, value)
    finally:
        a.FIELDS.clear()
        a.FIELDS.update(old)
    a.tap(ui, "Сохранить черновик")
    a.screen("Написать")
    a.screen("Обновить почту")
    a.restart()
    tap("Папки")
    tap("Открыть папку Черновики")
    ui = a.screen(subject)
    a.check(a.has(ui, "Синхронизирован"), "нет подтверждения синхронизации")
    a.tap(ui, subject)
    ui = a.screen("Сохранить черновик")
    for name, value in values.items():
        a.check(a.field(ui, name).get("text") == value, "содержимое изменилось")
    a.check(not a.field(ui, "Копия").get("text") and a.has(ui, address), "лишний адрес")
    a.step("Черновик синхронизирован и восстановлен после перезапуска")
    a.tap(ui, "Отправить")
    ui = a.screen("Да, отправить")
    a.check(a.has(ui, subject) and sum(n.get("text") == address for n in ui.iter("node")) == 2,
            "не совпали адреса отправителя и получателя")
    a.tap(ui, "Да, отправить")
    a.screen("Написать")
    a.screen("Обновить почту")
    tap("Папки")
    tap("Открыть папку Отправленные")
    a.screen(subject)

    def matching(prefix):
        items = []
        for path in work.glob(prefix + "-*.eml"):
            message = BytesParser(policy=policy.default).parsebytes(path.read_bytes())
            if message["Subject"] == subject:
                a.check(message.get_body(("plain",)).get_content().strip() == body, "не совпал текст")
                items.append(path.read_bytes())
        a.check(len(items) == 1, "ожидалось одно письмо " + prefix)
        return items[0]

    a.check(matching("smtp") == matching("Sent"), "не совпали копии письма")
    a.step("Одна передача SMTP, идентичная копия в IMAP")
    tap("Папки")
    tap("Открыть папку Входящие")
    tap("Встреча в пятницу")
    for title, prefix in [("Ответить", "Re:"), ("Ответить всем", "Re:"), ("Переслать", "Fwd:")]:
        tap(title)
        ui = a.screen("Сохранить черновик")
        a.check(a.field(ui, "Тема").get("text").startswith(prefix), "тема")
        recipient = a.field(ui, "Кому").get("text")
        if prefix == "Re:":
            a.check("sender" in recipient, "ответ")
        else:
            a.check(not recipient and a.has(ui, "check.txt"), "пересылка")
            a.tap(ui, "check.txt")
            ui = a.wait("нет содержимого вложения в редакторе", lambda p:
                        a.has(p, "Закрыть") and any(n.get("text", "").strip() == "KotLetter attachment check"
                                                    for n in p.iter("node")))
            a.tap(ui, "Закрыть")
            ui = a.screen("Сохранить черновик")
            a.check(a.has(ui, "check.txt"), "предпросмотр удалил вложение")
            a.step("Вложение прочитано до отправки, редактор остался открыт")
        a.step(title)
        a.tap(ui, a.BACK)
    tap(a.BACK)
    a.screen("Написать")


if __name__ == "__main__":
    test(Path(sys.argv[1]))
