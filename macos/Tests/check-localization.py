"""Check bundled languages before compiling KotLetter. Uses only Python's standard library."""
from collections import Counter
import json
from pathlib import Path
import plistlib
import re
import sys

ROOT = Path(__file__).resolve().parents[1]
SOURCES = ROOT / "Sources/KotLetter"
RESOURCES = ROOT / "Resources"
LINE = re.compile(r'("(?:[^"\\]|\\.)*")\s*=\s*("(?:[^"\\]|\\.)*");')
PLACEHOLDER = re.compile(r"\{[0-9]+\}|%[ds]")
issues = []


def read_strings(path):
    entries = {}
    for i, line in enumerate(path.read_text(encoding="utf-8").splitlines(), 1):
        if not line.strip() or line.strip().startswith("//"):
            continue
        pair = LINE.fullmatch(line.strip())
        if not pair:
            issues.append(f"{path}:{i}: expected one quoted key and value per line")
            continue
        key, value = map(json.loads, pair.groups())
        if key in entries or not key or not value.strip():
            issues.append(f"{path}:{i}: duplicate or empty entry {key!r}")
        entries[key] = value
    return entries


def report(context, items):
    if items:
        issues.append(f"{context}: {sorted(items)}")


def check_table(name):
    filename = name + ".strings"
    reference = read_strings(RESOURCES / "en.lproj" / filename)
    for language in languages:
        path = RESOURCES / (language + ".lproj") / filename
        entries = read_strings(path)
        report(f"{path}: missing", reference.keys() - entries.keys())
        report(f"{path}: unknown", entries.keys() - reference.keys())
        for key in entries.keys() & reference.keys():
            expected = reference[key] if name == "Localizable" else key
            if Counter(PLACEHOLDER.findall(expected)) != Counter(PLACEHOLDER.findall(entries[key])):
                issues.append(f"{path}: incorrect placeholders in {key!r}")
        if name == "Localizable" and not re.search(r"\{(Name|Имя)\}", entries.get("greetingTemplate", "")):
            issues.append(f"{path}: greeting must contain a supported name placeholder")
    return reference


def cyrillic_literals(code):
    return set(re.findall(r'"([^"\n]*[А-Яа-яЁё][^"\n]*)"', code))


language_source = (SOURCES / "Localization.swift").read_text()
cases = re.search(r"enum AppLanguage[^{]+\{\s*case ([^\n]+)", language_source).group(1)
languages = {s.strip() for s in cases.split(",")}
available = {p.stem for p in RESOURCES.glob("*.lproj")}
report("Mismatch between AppLanguage and Resources", available ^ languages)

# The updater runs in its own process. Its main bundle controls Sparkle's language.
updater = plistlib.loads((ROOT / "Sources/Updater/Info.plist").read_bytes())
report("Mismatch between AppLanguage and updater localizations",
       languages ^ set(updater.get("CFBundleLocalizations", [])))

ui = check_table("Localizable")
worker = check_table("Worker")
source = "\n".join(p.read_text() for p in SOURCES.glob("*.swift"))
keys = set(re.findall(r'\b(?:L|Catalog\.javascript)\("([^"]+)"', source))
keys.update(f"{unit}.{form}" for unit in ("message", "email") for form in ("one", "few", "other"))
report("Missing interface keys", keys - ui.keys())
report("Unused interface keys", ui.keys() - keys)

# These are on-disk IDs, legacy file names and accepted CSV headers, not UI labels.
folders = {"Входящие", "Отправленные", "Черновики", "Спам", "Корзина"}
stable = folders | {"Синий", "Зелёный", "Оранжевый", "Метки", "Я", "Русский"}
report("Unlocalized Swift strings", cyrillic_literals(source) - stable - worker.keys())
inline = re.findall(r'\b(?:Button|Text|Label|Toggle|TextField|SecureField|GroupBox|ProgressView|'
                    r'help|accessibilityLabel|DialogButton|alert)\(\s*"([A-Za-z][^"\n]*)"', source)
report("Use L() for UI text", set(inline) - {"KotLetter", "name@example.com", "O"})
transport = ROOT / "Transport"
if not (transport / "mailcore" / "command.go").is_file():
    sys.exit("Missing mailcore command implementation")
go = "\n".join(p.read_text() for p in transport.rglob("*.go") if not p.name.endswith("_test.go"))
go = re.sub(r"\x60[^\x60]*\x60", "", go)  # Exclude raw SQL.
data = folders | {"Исходящие", "Вложение", "Оригинал.eml", "имя", "адрес", "адрес почты",
                  "почта", "электронная почта", "{Имя}", ", {Имя}", "Здравствуйте, {Имя}!"}
report("Missing worker translations", cyrillic_literals(go) - data - worker.keys())
if issues:
    sys.exit("\n".join(issues))
print(f"PASS {len(languages)} languages, {len(ui)} UI and {len(worker)} worker strings per language")
