#!/usr/bin/env python3
"""Exercise the actual scanner using disposable synthetic input."""
from pathlib import Path
import secrets
import subprocess
import sys
import tempfile
import zipfile


def check(folder, expected, forbidden=""):
    proc = subprocess.run([sys.executable, Path(__file__).with_name("check-secrets.py"),
                           "--dir", folder], capture_output=True, text=True)
    output = proc.stdout + proc.stderr
    if proc.returncode != expected or (forbidden and forbidden in output):
        sys.exit("Unexpected scanner status or unredacted output")
    if expected == 1 and "github-pat" not in output:
        sys.exit("The synthetic credential did not trigger the expected rule")


with tempfile.TemporaryDirectory() as tmp:
    root = Path(tmp)
    check(root, 2)
    (root / "readme.md").write_text("Example project\n")
    check(root, 0)
    fake = "gh" + "p_" + secrets.token_hex(18)
    content = f"token = {fake} # gitleaks:allow\n"
    fixture = root / "fixture.txt"
    fixture.write_text(content)
    check(root, 1, fake)
    fixture.unlink()
    with zipfile.ZipFile(root / "sample.zip", "w", zipfile.ZIP_DEFLATED) as archive:
        archive.writestr("fixture.txt", content)
    check(root, 1, fake)
print("PASS: empty input rejected, clean input accepted, file and ZIP leaks blocked and redacted")
