"""Check Android's default (English) and Russian string resources offline."""

from pathlib import Path
import re
import unittest
from xml.etree import ElementTree


RES = Path(__file__).resolve().parents[1] / "app/src/main/res"
# The catalogs use indexed Java format arguments. Translators can reorder
# arguments, but must preserve each index, type and number of occurrences.
ARGUMENT = re.compile(r"%([1-9]\d*)\$[-#+ ,0(]*\d*(?:\.\d+)?([tT]?[a-zA-Z])")


def catalog(directory):
    result = {}
    for path in sorted((RES / directory).glob("*.xml")):
        for item in ElementTree.parse(path).getroot().findall("string"):
            if item.get("translatable") == "false":
                continue
            name = item.attrib["name"]
            if name in result:
                raise AssertionError(f"Duplicate string {name} in {path}")
            result[name] = "".join(item.itertext())
    return result


class LocaleTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.english = catalog("values")
        cls.russian = catalog("values-ru")

    def test_complete_translation(self):
        self.assertTrue(self.english)
        self.assertSetEqual(set(self.english), set(self.russian))
        for name, text in self.english.items():
            with self.subTest(name=name):
                self.assertTrue(text.strip())
                self.assertTrue(self.russian[name].strip())

    def test_default_language_is_english(self):
        self.assertEqual(self.english["settings_title"], "Settings")
        self.assertEqual(self.russian["settings_title"], "Настройки")
        for name, text in self.english.items():
            # Language names are always displayed in their own language.
            if name != "language_russian":
                self.assertNotRegex(text, "[А-Яа-яЁё]", name)

    def test_format_arguments(self):
        for name in self.english.keys() & self.russian.keys():
            with self.subTest(name=name):
                args = []
                for text in (self.english[name], self.russian[name]):
                    text = text.replace("%%", "")
                    self.assertNotIn("%", ARGUMENT.sub("", text))
                    args.append(ARGUMENT.findall(text))
                self.assertCountEqual(*args)


if __name__ == "__main__":
    unittest.main()
