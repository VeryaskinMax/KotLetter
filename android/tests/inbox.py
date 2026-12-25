"""Smoke test for the KotLetter demo installed on its isolated Android emulator."""

import os
import re
import shutil
import subprocess
import time
from pathlib import Path
from xml.etree import ElementTree as ET

PREVIEW = Path(__file__).resolve().parents[1] / "build" / "preview"
ADB = shutil.which("adb") or str(Path.home() / "Library/Android/sdk/platform-tools/adb")
DEVICE = os.environ.get("ANDROID_SERIAL", "emulator-5582")
PKG = "ru.kotletter.android.demo"
ACTIVITY = PKG + "/ru.kotletter.android.MainActivity"
ALL, NEW, STARRED = "Все", "Непрочитанные", "Важные"
ADD, REMOVE = "Отметить как важное", "Убрать из важных"
BACK, UNREAD = "Назад", "Отметить непрочитанным"
ANNA, ILYA, ELENA = "Анна Соколова", "Илья Воронов", "Елена Волкова"
NAMES = [
    ANNA,
    ILYA,
    "Маяк",
    "Полина Орлова",
    "Денис Ким",
    ELENA,
    "Кинотеатр «Луч»",
    "Михаил Беляев",
    "Софья Лебедева",
    "Артём Лапин",
    "Бюро «Север»",
    "Мария Зайцева",
]
NEW_NAMES = [ANNA, "Маяк", ELENA, "Артём Лапин"]
BODY = (
    "Подготовила два варианта главной страницы. В первом сразу видны наши проекты, "
    "во втором больше места для истории студии. Мне больше нравится первый. "
    "На телефоне фотографии хорошо смотрятся в одну колонку, а до контактов можно "
    "добраться одним нажатием. Какой вариант покажем ребятам на встрече? Аня"
)


def adb(*args):
    return subprocess.run(
        [ADB, "-s", DEVICE, *map(str, args)], capture_output=True, timeout=18, check=True
    ).stdout


def shell(*args):
    return adb("shell", *args).decode().strip()


def check(value, reason):
    if not value:
        raise AssertionError(reason)


def step(text):
    print("PASS", text, flush=True)


def read():
    raw = adb("exec-out", "uiautomator", "dump", "/dev/tty")
    start, end = raw.find(b"<hierarchy"), raw.find(b"</hierarchy>")
    if start < 0 or end < start:
        return None
    xml = ET.fromstring(raw[start : end + len(b"</hierarchy>")])
    return next((n for n in xml.iter("node") if n.get("package") == PKG), None)


def label(root, name):
    return next((n for n in root.iter("node") if name in (n.get("text"), n.get("content-desc"))), None)


def has(root, name):
    return label(root, name) is not None


def selected(root, tab):
    return any(n.get("selected") == "true" and has(n, tab) for n in root.iter("node"))


def edit(root):
    return next((n for n in root.iter("node") if n.get("class") == "android.widget.EditText"), None)


def names(root):
    return [n.get("text") for n in root.iter("node") if n.get("text") in NAMES]


def row(root, sender):
    return next(
        (
            n
            for n in root.iter("node")
            if n.get("clickable") == "true" and has(n, sender) and (has(n, ADD) or has(n, REMOVE))
        ),
        None,
    )


def unread(root, count):
    return has(root, f"Непрочитанных писем {count}")


def anna_state(root, new, starred):
    a = row(root, ANNA)
    return (
        a is not None
        and has(a, "Макеты нового сайта")
        and has(a, "Непрочитанное") == new
        and has(a, REMOVE if starred else ADD)
    )


def top(root, new=True, starred=False):
    i = row(root, ILYA)
    return (
        has(root, "Демо")
        and selected(root, ALL)
        and unread(root, 4 if new else 3)
        and names(root)[:2] == [ANNA, ILYA]
        and anna_state(root, new, starred)
        and i is not None
        and has(i, REMOVE)
        and not has(i, "Непрочитанное")
    )


def wait(reason, predicate):
    deadline = time.monotonic() + 15
    while True:
        ui = read()
        if ui is not None and predicate(ui):
            return ui
        if time.monotonic() >= deadline:
            detail = (
                "демоприложение не найдено"
                if ui is None
                else (
                    f"в списке {len(names(ui))}, фильтр {[k for k in [ALL, NEW, STARRED] if selected(ui, k)]}, "
                    f"есть поиск {edit(ui) is not None}, есть ошибка {has(ui, 'Не удалось открыть тестовую почту')}"
                )
            )
            raise AssertionError(f"{reason} ({detail})")
        time.sleep(0.25)


def bounds(node):
    check(
        node is not None and node.get("package") == PKG and node.get("enabled") == "true",
        "нет доступного элемента приложения",
    )
    left, top, right, bottom = map(int, re.findall(r"-?\d+", node.get("bounds")))
    check(0 <= left < right and 0 <= top < bottom, "некорректные границы элемента")
    return left, top, right, bottom


def tap(root, name):
    target = label(root, name)
    check(target is not None, "нет элемента " + name)
    l, t, r, b = bounds(target)
    shell("input", "tap", (l + r) // 2, (t + b) // 2)


def reader(root):
    return (
        has(root, "Макеты нового сайта")
        and has(root, "anna@example.test")
        and has(root, UNREAD)
        and has(root, BACK)
        and has(root, REMOVE)
        and any(" ".join(n.get("text", "").split()) == BODY for n in root.iter("node"))
    )


def test():
    check(re.fullmatch(r"emulator-[0-9]+", DEVICE), "нужен эмулятор Android")
    check(shell("getprop", "ro.boot.qemu.avd_name") == "KotLetter_API_37", "неверный AVD")
    check(PKG == "ru.kotletter.android.demo", "разрешена только демоверсия")
    ui = wait("нет списка демопочты", lambda p: has(p, "Demo") or has(p, "Демо"))
    if has(ui, "Demo"):
        tap(ui, "Demo")
        tap(wait("нет выбора языка", lambda p: has(p, "Русский")), "Русский")
        tap(wait("демоверсия не перешла на русский", lambda p: has(p, "Понятно")), "Понятно")
    ui = wait("начальное состояние", top)
    step("Исходные флаги Анны и Ильи, счётчик непрочитанных 4")
    PREVIEW.mkdir(parents=True, exist_ok=True)
    (PREVIEW / "inbox.png").write_bytes(adb("exec-out", "screencap", "-p"))
    found = set(names(ui))
    for _ in range(4):
        if found == set(NAMES):
            break
        box = next((n for n in ui.iter("node") if n.get("scrollable") == "true" and names(n)), None)
        l, t, r, b = bounds(box)
        x = (l + r) // 2
        shell("input", "swipe", x, b - (b - t) // 6, x, t + (b - t) // 6, 430)
        ui = wait("прокрутка общего списка", lambda p: selected(p, ALL) and unread(p, 4) and names(p))
        found.update(names(ui))
    check(found == set(NAMES), f"при прокрутке найдено {len(found)} из 12 отправителей")
    step("При прокрутке найдены все 12 отправителей")
    # The last message is already read. Returning must preserve the scroll position.
    tap(ui, NAMES[-1])
    ui = wait("открытие последнего письма", lambda p: has(p, BACK) and has(p, "maria@example.test"))
    tap(ui, BACK)
    ui = wait("позиция после чтения", lambda p: selected(p, ALL) and NAMES[-1] in names(p))
    step("Возврат из письма сохраняет место в списке")
    tap(ui, NEW)
    ui = wait(
        "четыре непрочитанных",
        lambda p: (
            selected(p, NEW)
            and names(p) == NEW_NAMES
            and unread(p, 4)
            and all(row(p, s) is not None and has(row(p, s), "Непрочитанное") for s in NEW_NAMES)
        ),
    )
    step("Непрочитанные, ровно 4 ожидаемых письма")
    # The first starred message is the second item in All. A stale scroll
    # anchor used to hide the first item when the new results arrived late.
    for _ in range(3):
        tap(ui, STARRED)
        ui = wait(
            "два важных",
            lambda p: (
                selected(p, STARRED)
                and names(p) == [ILYA, ELENA]
                and all(row(p, s) is not None and has(row(p, s), REMOVE) for s in [ILYA, ELENA])
            ),
        )
        tap(ui, ALL)
        ui = wait("возврат ко всем", top)
    step("Три перехода из двух важных писем к началу общего списка")
    tap(ui, "Поиск писем")
    ui = wait("поле поиска", lambda p: edit(p) is not None and edit(p).get("focused") == "true")
    shell("input", "text", "anna")
    ui = wait(
        "поиск anna",
        lambda p: (
            names(p) == [ANNA]
            and has(p, "Очистить поиск")
            and edit(p) is not None
            and edit(p).get("focused") == "true"
        ),
    )
    step("Поиск по anna возвращает только Анну")
    shell("input", "text", "xxxnomatch998")
    ui = wait(
        "пустая выдача", lambda p: has(p, "Писем не найдено") and not names(p) and has(p, "Очистить поиск")
    )
    tap(ui, "Очистить поиск")
    ui = wait(
        "очистка поиска",
        lambda p: (
            edit(p) is not None
            and not has(p, "Очистить поиск")
            and names(p)[:2] == [ANNA, ILYA]
            and has(p, BACK)
        ),
    )
    tap(ui, BACK)
    ui = wait("выход из поиска", top)
    step("Пустая выдача, очистка и выход из поиска")
    tap(row(ui, ANNA), ADD)
    ui = wait("звезда Анны", lambda p: top(p, True, True))
    tap(ui, STARRED)
    ui = wait("три важных", lambda p: selected(p, STARRED) and names(p) == [ANNA, ILYA, ELENA])
    tap(ui, ALL)
    ui = wait("новая звезда в общем списке", lambda p: top(p, True, True))
    step("Письмо Анны добавлено в важные, их теперь 3")
    tap(ui, "Макеты нового сайта")
    ui = wait("весь текст письма, подпись и адрес Анны", reader)
    png = adb("exec-out", "screencap", "-p")
    check(png.startswith(b"\x89PNG\r\n\x1a\n"), "ошибка снимка экрана")
    (PREVIEW / "reader.png").write_bytes(png)
    tap(ui, BACK)
    ui = wait("после чтения осталось 3", lambda p: top(p, False, True))
    step("Текст письма совпадает полностью, счётчик 4 → 3, reader.png")
    shell("am", "force-stop", PKG)
    check(
        "Status: ok" in shell("am", "start", "-W", "-n", ACTIVITY), "не удалось перезапустить демоприложение"
    )
    ui = wait("сохранённые флаги после перезапуска", lambda p: top(p, False, True))
    step("После перезапуска сохранились прочитанность и звезда")
    tap(ui, "Макеты нового сайта")
    ui = wait("повторное открытие Анны", reader)
    tap(ui, UNREAD)
    ui = wait("вернуть непрочитанность", lambda p: top(p, True, True))
    tap(row(ui, ANNA), REMOVE)
    ui = wait("снять звезду", top)
    tap(ui, STARRED)
    ui = wait("исходные два важных", lambda p: selected(p, STARRED) and names(p) == [ILYA, ELENA])
    tap(ui, ALL)
    wait("восстановить исходный экран", top)
    step("Восстановлены исходные флаги и экран «Все», 4 непрочитанных, 2 важных")


if __name__ == "__main__":
    test()
