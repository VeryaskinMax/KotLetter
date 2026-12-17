"""Render localized Sparkle descriptions before signing the appcast."""
from html import escape
import json
from pathlib import Path
import plistlib
import sys
from xml.etree import ElementTree as ET


def description(path, language, version, url):
    notes = json.loads(path.read_text(encoding="utf-8"))
    if not isinstance(notes, dict) or notes.get("version") != version:
        raise ValueError(f"expected release notes for {version}")
    changes = notes.get("changes")
    if not isinstance(changes, list) or not changes:
        raise ValueError("expected a nonempty list of changes")
    if not all(isinstance(s, str) and s.strip() for s in [notes.get("title"), *changes, notes.get("link")]):
        raise ValueError("title, each change and link must be nonempty strings")

    # Escape plain text for HTML, then let ElementTree encode that HTML as XML text.
    items = "".join(f"<li>{escape(change.strip())}</li>" for change in changes)
    node = ET.Element("description", {"xml:lang": language})
    node.text = (f'<h3>{escape(notes["title"])} {escape(version)}</h3>'
                 f'<ul>{items}</ul><p><a href="{escape(url)}">{escape(notes["link"])}</a></p>')
    xml = ET.tostring(node, encoding="unicode")
    ET.fromstring(xml)  # Also reject control characters forbidden in XML.
    return xml


def main():
    version, url = sys.argv[1:]
    updater = plistlib.loads(Path("Sources/Updater/Info.plist").read_bytes())
    languages = updater["CFBundleLocalizations"]
    if not languages or len(set(languages)) != len(languages):
        sys.exit("Missing or duplicate updater languages")
    nodes = []
    for language in languages:
        path = Path("Resources") / f"{language}.lproj" / "ReleaseNotes.json"
        try:
            nodes.append(description(path, language, version, url))
        except (OSError, ValueError, ET.ParseError) as error:
            sys.exit(f"{path}: {error}")
    print("\n".join(nodes))


if __name__ == "__main__":
    main()
