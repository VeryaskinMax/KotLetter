"""Check the shipping notes and exercise failures without using signing keys."""
import json
from pathlib import Path
import plistlib
import subprocess
import sys
import tempfile
import unittest
from xml.etree import ElementTree as ET

ROOT = Path(__file__).resolve().parents[1]
VERSION = plistlib.loads((ROOT / "Info.plist").read_bytes())["CFBundleShortVersionString"]
LINK = f"https://github.com/VeryaskinMax/KotLetter/releases/tag/v{VERSION}"
LANG = "{http://www.w3.org/XML/1998/namespace}lang"


def render(root):
    return subprocess.run([sys.executable, ROOT / "Packaging/update-notes.py", VERSION, LINK],
                          cwd=root, capture_output=True, text=True)


class UpdateNotes(unittest.TestCase):
    def test_release(self):
        result = render(ROOT)
        self.assertEqual(result.returncode, 0, result.stderr)
        nodes = ET.fromstring(f"<item>{result.stdout}</item>").findall("description")
        languages = sorted(p.stem for p in (ROOT / "Resources").glob("*.lproj"))
        self.assertCountEqual([node.get(LANG) for node in nodes], languages)
        for node in nodes:
            language = node.get(LANG)
            notes = json.loads((ROOT / "Resources" / f"{language}.lproj/ReleaseNotes.json").read_text())
            body = ET.fromstring(f"<body>{node.text}</body>")
            self.assertEqual(body.findtext("h3"), f'{notes["title"]} {VERSION}')
            self.assertEqual([li.text for li in body.findall("ul/li")], [s.strip() for s in notes["changes"]])
            self.assertEqual(body.findtext("p/a"), notes["link"])
            self.assertEqual(body.find("p/a").get("href"), LINK)

    def test_inputs(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            info = root / "Sources/Updater/Info.plist"
            info.parent.mkdir(parents=True)
            info.write_bytes(plistlib.dumps({"CFBundleLocalizations": ["en", "ru"]}))
            notes = {"version": VERSION, "title": "News", "changes": ["A & B", "<script>]]>"], "link": "More"}
            for lang in ["en", "ru"]:
                path = root / f"Resources/{lang}.lproj/ReleaseNotes.json"
                path.parent.mkdir(parents=True)
                path.write_text(json.dumps(notes))
            result = render(root)
            self.assertEqual(result.returncode, 0, result.stderr)
            html = ET.fromstring(f"<item>{result.stdout}</item>").findtext("description")
            self.assertIn("<li>A &amp; B</li><li>&lt;script&gt;]]&gt;</li>", html)
            path = root / "Resources/ru.lproj/ReleaseNotes.json"
            path.unlink()
            for case in [None, {"version": "old"}, {"changes": []}, {"changes": ["ok", " "]},
                         {"changes": "text"}, {"title": ""}, {"link": None}, {"changes": ["\u0000"]}]:
                with self.subTest(case=case):
                    if case is not None:
                        path.write_text(json.dumps({**notes, **case}))
                    result = render(root)
                    self.assertNotEqual(result.returncode, 0)
                    self.assertIn("ru.lproj/ReleaseNotes.json", result.stderr)
                    self.assertEqual(result.stdout, "")


if __name__ == "__main__":
    unittest.main()
