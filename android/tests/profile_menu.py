"""Test two independent folder trees and sync history on the --threads --both fixture."""

import argparse
import re
from pathlib import Path

import account as a
from search_setup import READER, SECOND, inbox, preflight, select_inbox


def diagnostic_rows(work, deliver):
    a.open_section(inbox(READER), "Диагностика")
    ui = a.wait("статистика обоих ящиков не загрузилась", lambda p:
                all(a.has(p, s) for s in ("Почта на устройстве", READER, SECOND, "Обновить статистику почты")))
    labels = [n.get("text", "") for n in ui.iter("node")]
    for address, messages in [(READER, 8), (SECOND, 1)]:
        row = labels[labels.index(address) + 1:]
        row = [label for label in row if label][:3]
        a.check(len(row) == 3 and row[0].startswith(f"Писем {messages} · На диске ")
                and row[1].startswith("Последняя успешная проверка")
                and row[2].startswith("Время ") and "Получено писем" in row[2],
                f"неверные данные диагностики {address}")
    a.step("Количество писем и результат проверки видны отдельно для каждого профиля")
    if deliver:
        a.check(not (work / "folder-mail-test").exists(), "проверку уведомлений запускайте отдельно")
        (work / "second" / "new-mail").touch(exist_ok=False)

        def arrived(screen):
            texts = [n.get("text", "") for n in screen.iter("node")]
            return (a.has(screen, "Диагностика") and
                    all(any(text.startswith(f"Писем {count} · На диске ") for text in texts)
                        for count in [10, 8, 2]))

        ui = a.wait("счётчики не обновились при получении письма во втором ящике", arrived)
        a.step("Без нажатия кнопок итого стало 10, у первого профиля осталось 8, у второго стало 2")
    a.close_section(ui)


def position(node):
    left, top, right, bottom = map(int, re.findall(r"\d+", node.get("bounds")))
    return (left + right) // 2, (top + bottom) // 2


def reorder(first, second):
    ui = a.open_section(inbox(READER), "Почтовые профили")
    a.tap(ui, "Порядок профилей")
    src, dst = [f"Переместить {address}" for address in (first, second)]
    ui = a.screen(dst)
    x, y = position(a.label(ui, src))
    _, end = position(a.label(ui, dst))
    a.check(y < end, "неверный исходный порядок профилей")
    a.shell("input", "swipe", x, y, x, end, 420)
    a.tap(a.screen("Сохранить порядок"), "Сохранить порядок")
    a.close_section(a.screen("Добавить профиль"))
    a.restart()
    a.tap(inbox(READER), "Папки")
    collapsed, expanded = f"Развернуть профиль {SECOND}", f"Свернуть профиль {READER}"
    ui = a.screen(collapsed)
    y1, y2 = [position(a.label(ui, name))[1] for name in (collapsed, expanded)]
    a.check((y1 < y2) == (second == SECOND), "порядок профилей не сохранился в меню")
    a.tap(ui, a.BACK)


def test(work, deliver):
    preflight(work, threads=True, both=True)
    a.restart()
    diagnostic_rows(work, deliver)
    a.tap(inbox(READER), "Папки")
    expanded = [f"Свернуть профиль {addr}" for addr in (READER, SECOND)]
    collapsed = f"Развернуть профиль {SECOND}"
    a.tap(a.screen(collapsed), collapsed)

    def both(p):
        return all(a.has(p, name) for name in expanded) and a.has(p, "Назад")

    ui = a.wait("должны одновременно раскрыться два профиля", both)
    a.tap(ui, expanded[1])
    ui = a.screen(collapsed)
    a.check(a.has(ui, expanded[0]), "при сворачивании второго профиля закрылся первый")
    select_inbox(SECOND)
    a.tap(inbox(SECOND), "Папки")
    a.wait("после перехода пропало состояние дерева", both)
    select_inbox(READER)
    inbox(READER)
    a.step("Два раскрытых ящика, независимое сворачивание и переход туда и обратно")
    a.shell("input", "keyevent", "KEYCODE_BACK")
    inbox(SECOND)
    a.shell("input", "keyevent", "KEYCODE_BACK")
    a.tap(inbox(READER), "Папки")
    drafts = "Открыть папку Черновики"
    a.tap(a.screen(drafts), drafts)
    ui = a.wait("нет списка черновиков", lambda p: a.has(p, "Черновики") and a.has(p, "Написать"))
    x, y = position(ui)
    a.shell("input", "swipe", 3 * x // 2, y, x // 2, y, 300)
    inbox(READER)
    a.step("Системный возврат между профилями и свайп из черновиков")
    reorder(READER, SECOND)
    reorder(SECOND, READER)
    a.step("Порядок профилей сохранён после перезапуска, активный профиль не изменился")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("fixture", type=Path)
    parser.add_argument("--delivery", action="store_true", help="добавить письмо во второй тестовый ящик")
    args = parser.parse_args()
    test(args.fixture, args.delivery)
