"""Run on an isolated emulator with a Russian Dev inbox, reader@example.test,
a nonempty signature and the on-screen keyboard enabled. No mail is sent.
"""

import time

import account as a


def keyboard_shown():
    status = a.shell("dumpsys", "input_method")
    a.check("mInputShown=" in status, "не удалось определить состояние клавиатуры")
    return "mInputShown=true" in status


def test():
    a.check(a.DEVICE.startswith("emulator-") and a.PKG == "ru.kotletter.android.dev", "нужен тестовый эмулятор")
    ui = a.screen("Написать")
    a.check(a.has(ui, "reader@example.test"), "нужен тестовый профиль")
    a.tap(ui, "Написать")
    title, body = "Новое письмо", "Текст письма"
    ui = a.screen(title)
    field = a.field(ui, body)
    a.check(field is not None and field.get("text", "").strip(), "для воспроизведения нужна подпись")
    signature = field.get("text").strip()
    for name in ("Кому", "Копия", body):
        a.tap(a.screen(name), name)
    for attempt in range(2):
        if attempt:
            a.tap(a.screen(body), body)
        time.sleep(0.8)
        a.check(keyboard_shown(), "клавиатура не открылась")
        a.shell("input", "keyevent", "BACK")
        time.sleep(0.7)
        # Repeated restarts can leave the IME hidden in a single snapshot.
        for _ in range(8):
            a.check(not keyboard_shown(), "клавиатура открылась повторно")
            time.sleep(0.15)
        ui = a.screen(title)
        field = a.field(ui, body)
        a.check(field is not None and field.get("text", "").strip() == signature, "подпись изменилась")
    a.tap(ui, a.BACK)
    a.screen("Написать")
    a.step("Клавиатура закрывается с первого раза, редактор и подпись остаются на месте")


if __name__ == "__main__":
    test()
